(() => {
  'use strict';

  const state = {
    info: null,
    servers: [],
    selectedId: null,
    activeTab: 'console',
    logSource: null,
    logServerId: null,
    properties: {},
    javaPollTimer: null,
    refreshTimer: null,
    versionsRequestSeq: 0,
    autoMode: 'app',
    installedApps: [],
    lastNotifId: 0,
    unreadNotifs: 0,
    publicIP: '',
    updateStatus: null,
    updatePollTimer: null,
    relaunching: false,
    internetPollTimer: null,
  };

  const PROPERTY_DEFS = [
    { key: 'motd', label: 'MOTD', type: 'text', hint: 'Message shown below the server name in Minecraft' },
    { key: 'server-port', label: 'Server Port', type: 'number', min: 1024, max: 65535, hint: 'Default Java Edition port is 25565' },
    { key: 'gamemode', label: 'Game Mode', type: 'select', options: ['survival', 'creative', 'adventure', 'spectator'] },
    { key: 'difficulty', label: 'Difficulty', type: 'select', options: ['peaceful', 'easy', 'normal', 'hard'] },
    { key: 'max-players', label: 'Max Players', type: 'number', min: 1, max: 1000 },
    { key: 'view-distance', label: 'View Distance', type: 'number', min: 3, max: 32, hint: 'Chunks sent to clients (10 recommended)' },
    { key: 'simulation-distance', label: 'Simulation Distance', type: 'number', min: 3, max: 32, hint: 'Active tick radius in chunks' },
    { key: 'spawn-protection', label: 'Spawn Protection', type: 'number', min: 0, max: 128, hint: 'Radius around spawn protected from non-ops' },
    { key: 'level-name', label: 'World Folder Name', type: 'text', hint: 'Default is world' },
    { key: 'level-seed', label: 'World Seed', type: 'text', hint: 'Only applies when generating a new world' },
    { key: 'online-mode', label: 'Online Mode (Mojang Auth)', type: 'bool', hint: 'Keep enabled for official accounts' },
    { key: 'pvp', label: 'Allow PvP', type: 'bool', hint: 'Let players damage each other' },
    { key: 'white-list', label: 'Whitelist', type: 'bool', hint: 'Only allow whitelisted players to join' },
    { key: 'allow-nether', label: 'Allow Nether', type: 'bool' },
    { key: 'hardcore', label: 'Hardcore Mode', type: 'bool' },
    { key: 'enable-command-block', label: 'Command Blocks', type: 'bool' },
  ];

  const KNOWN_PROP_KEYS = new Set(PROPERTY_DEFS.map((d) => d.key));
  const OPTIMIZED_JVM_FLAGS =
    '-XX:+UseG1GC -XX:+ParallelRefProcEnabled -XX:MaxGCPauseMillis=200 -XX:+UnlockExperimentalVMOptions -XX:+DisableExplicitGC -XX:+AlwaysPreTouch -XX:G1NewSizePercent=30 -XX:G1MaxNewSizePercent=40 -XX:G1HeapRegionSize=8M -XX:G1ReservePercent=20 -XX:G1HeapWastePercent=5 -XX:G1MixedGCCountTarget=4 -XX:InitiatingHeapOccupancyPercent=15 -XX:G1MixedGCLiveThresholdPercent=90 -XX:G1RSetUpdatingPauseTimePercent=5 -XX:SurvivorRatio=32 -XX:+PerfDisableSharedMem -XX:MaxTenuringThreshold=1';

  const $ = (id) => document.getElementById(id);

  function toast(message, type = 'info') {
    const el = document.createElement('div');
    el.className = `toast ${type}`;
    el.textContent = message;
    $('toast-container').appendChild(el);
    setTimeout(() => el.remove(), 4200);
  }

  function sendBrowserNotification(title, body) {
    if (!('Notification' in window) || Notification.permission !== 'granted') return;
    try {
      new Notification(title, { body });
    } catch (_) {}
  }

  async function api(path, options = {}) {
    const headers = { ...(options.headers || {}) };
    if (options.body && !headers['Content-Type']) {
      headers['Content-Type'] = 'application/json';
    }
    const resp = await fetch(path, { ...options, headers });
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) {
      throw new Error(data.error || `Request failed (${resp.status})`);
    }
    return data;
  }

  function formatBytes(bytes) {
    if (!bytes || bytes <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB'];
    let i = 0;
    let val = bytes;
    while (val >= 1024 && i < units.length - 1) {
      val /= 1024;
      i++;
    }
    return `${val.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
  }

  function getSelectedServer() {
    return state.servers.find((s) => s.id === state.selectedId) || null;
  }

  async function loadInfo() {
    try {
      state.info = await api('/api/info');
      const osLabel = state.info.os === 'windows' ? 'Windows' : state.info.os === 'darwin' ? 'macOS' : 'Linux';
      $('host-meta').textContent = `v${state.info.version} · ${osLabel}/${state.info.arch}`;
      $('topbar-version-pill').textContent = `v${state.info.version}`;
      $('srv-app-version').textContent = `v${state.info.version}`;
      $('settings-version-label').textContent = `v${state.info.version}`;
      $('settings-exe-path').textContent = state.info.exePath || '—';
      $('settings-data-dir').textContent = state.info.dataDir || '—';
      $('settings-platform').textContent = `${osLabel}/${state.info.arch}`;
      $('data-dir-label').textContent = state.info.dataDir;
      $('data-dir-label').title = state.info.dataDir;
    } catch (_) {
      $('host-meta').textContent = 'Offline';
    }
  }

  async function pollNotifications(initial = false) {
    try {
      const url = initial ? '/api/notifications' : `/api/notifications?after=${state.lastNotifId}`;
      const data = await api(url);
      const events = data.events || [];
      if (initial) {
        if (events.length > 0) {
          state.lastNotifId = Math.max(...events.map((e) => e.id));
        }
        return;
      }
      for (const ev of events) {
        if (ev.id > state.lastNotifId) state.lastNotifId = ev.id;
        toast(`${ev.title}: ${ev.message}`, ev.level || 'info');
        sendBrowserNotification(ev.title, ev.message);
        state.unreadNotifs++;
      }
      updateNotifBadge();
    } catch (_) {}
  }

  function updateNotifBadge() {
    const badge = $('notif-badge');
    badge.classList.toggle('hidden', state.unreadNotifs <= 0);
    badge.textContent = String(state.unreadNotifs > 99 ? '99+' : state.unreadNotifs);
  }

  async function openNotificationsModal() {
    state.unreadNotifs = 0;
    updateNotifBadge();
    $('modal-notifications').showModal();
    try {
      const data = await api('/api/notifications');
      const list = $('notif-history-list');
      list.replaceChildren();
      const events = data.events || [];
      if (events.length === 0) {
        const empty = document.createElement('p');
        empty.className = 'muted-text';
        empty.textContent = 'No notifications yet. Server online, auto-launch, and error alerts appear here.';
        list.appendChild(empty);
        return;
      }
      for (const ev of events) {
        const row = document.createElement('div');
        row.className = `notif-row ${ev.level || 'info'}`;
        const head = document.createElement('div');
        head.className = 'notif-row-head';
        const title = document.createElement('strong');
        title.textContent = ev.title;
        const ts = document.createElement('span');
        ts.className = 'muted-label tabular';
        ts.textContent = new Date(ev.timestamp).toLocaleTimeString();
        head.append(title, ts);
        const msg = document.createElement('div');
        msg.className = 'notif-row-msg';
        msg.textContent = ev.message;
        row.append(head, msg);
        list.appendChild(row);
      }
    } catch (err) {
      toast(err.message, 'error');
    }
  }

  async function refreshServers() {
    try {
      const data = await api('/api/servers');
      state.servers = data.servers || [];
      if (state.selectedId && !state.servers.some((s) => s.id === state.selectedId)) {
        state.selectedId = state.servers[0]?.id || null;
      }
      if (!state.selectedId && state.servers.length > 0) {
        state.selectedId = state.servers[0].id;
      }
      renderSidebar();
      renderSelectedServer();
    } catch (_) {}
  }

  function renderSidebar() {
    const list = $('server-list');
    $('server-count').textContent = String(state.servers.length);
    list.replaceChildren();

    if (state.servers.length === 0) {
      const empty = document.createElement('div');
      empty.className = 'sidebar-empty';
      empty.textContent = 'No servers yet. Click "New Server" to get started.';
      list.appendChild(empty);
      return;
    }

    for (const srv of state.servers) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = `server-item${srv.id === state.selectedId ? ' active' : ''}`;
      btn.addEventListener('click', () => selectServer(srv.id));

      const top = document.createElement('div');
      top.className = 'server-item-top';

      const dot = document.createElement('span');
      dot.className = `status-dot ${srv.status}`;

      const name = document.createElement('span');
      name.className = 'server-item-name';
      name.textContent = srv.name;

      top.append(dot, name);
      const cState = state.cloudStatusMap?.[srv.id];
      if (cState === 'connected' || cState === 'disconnected') {
        const cDot = document.createElement('span');
        cDot.className = `sidebar-cloud-dot ${cState}`;
        cDot.title = cState === 'connected' ? 'Cloud connected' : 'Cloud not connected';
        top.appendChild(cDot);
      }

      const sub = document.createElement('div');
      sub.className = 'server-item-sub';
      const typeSpan = document.createElement('span');
      typeSpan.textContent = `${srv.type} ${srv.mcVersion}`;
      const portSpan = document.createElement('span');
      portSpan.textContent = `:${srv.port}`;
      sub.append(typeSpan, portSpan);
      if (srv.status === 'running' && srv.stats) {
        const onl = document.createElement('span');
        onl.style.color = '#6ee7a8';
        onl.textContent = `${srv.stats.onlineCount || 0}/${srv.stats.maxPlayers || 20} online`;
        sub.appendChild(onl);
      }

      btn.append(top, sub);
      list.appendChild(btn);
    }
  }

  function selectServer(id) {
    if (state.selectedId === id) return;
    state.selectedId = id;
    try { localStorage.setItem('minehost.selectedId', id || ''); } catch (_) {}
    renderSidebar();
    renderSelectedServer();
    if (state.activeTab === 'properties') {
      loadProperties(id);
    } else if (state.activeTab === 'players') {
      loadPlayers(id);
    }
    syncSettingsForm();
  }

  function renderSelectedServer() {
    const srv = getSelectedServer();
    if (!srv) {
      $('empty-state').classList.remove('hidden');
      $('server-detail').classList.add('hidden');
      closeLogStream();
      return;
    }

    $('empty-state').classList.add('hidden');
    $('server-detail').classList.remove('hidden');

    $('srv-name').textContent = srv.name;
    const badge = $('srv-status-badge');
    badge.className = `status-badge ${srv.status}`;
    badge.textContent = srv.status;

    const verifyBadge = $('srv-verify-badge');
    if (srv.onlineMode) {
      verifyBadge.className = 'meta-chip verify-chip verified';
      verifyBadge.textContent = srv.whitelistEnabled ? 'Mojang Verified · Whitelist ON' : 'Mojang Verified';
    } else {
      verifyBadge.className = 'meta-chip verify-chip offline';
      verifyBadge.textContent = srv.whitelistEnabled ? 'Offline Mode · Whitelist ON' : 'Offline Mode (Unverified)';
    }

    if (state.lastCloudCheckId !== srv.id) {
      state.lastCloudCheckId = srv.id;
      updateHeaderCloudBadge(srv.id);
    }

    $('srv-build-badge').textContent = srv.buildLabel || `${srv.type} ${srv.mcVersion}`;
    $('srv-java-badge').textContent = `Java ${srv.javaMajor || '?'}`;
    $('srv-mem-badge').textContent = `${srv.memoryMB} MB RAM`;
    $('srv-size-badge').textContent = formatBytes(srv.dirSizeBytes);

    const stats = srv.stats || {};
    const showLiveStats = srv.status === 'running' || srv.status === 'starting' || srv.status === 'stopping';
    $('srv-live-stats').classList.toggle('hidden', !showLiveStats);
    if (showLiveStats) {
      $('stat-cpu').textContent = `${(stats.cpuPercent || 0).toFixed(1)}%`;
      $('stat-ram').textContent = `${stats.memoryRssMB || 0} / ${stats.memoryLimitMB || srv.memoryMB} MB`;
      $('stat-uptime').textContent = formatDuration(stats.uptimeSeconds || 0);
      $('stat-online').textContent = `${stats.onlineCount || 0} / ${stats.maxPlayers || 20}`;
      if (stats.tps) {
        $('stat-tps').textContent = stats.tps;
        $('stat-tps-wrap').classList.remove('hidden');
      } else {
        $('stat-tps-wrap').classList.add('hidden');
      }
    }
    renderOnlinePlayers(srv);

    const pidBadge = $('srv-pid-badge');
    if (srv.pid) {
      pidBadge.textContent = `PID ${srv.pid}`;
      pidBadge.classList.remove('hidden');
    } else {
      pidBadge.classList.add('hidden');
    }

    $('srv-join-local').textContent = srv.joinLocal;
    if (srv.joinLan) {
      $('srv-join-lan').textContent = srv.joinLan;
      $('btn-copy-lan').classList.remove('hidden');
    } else {
      $('btn-copy-lan').classList.add('hidden');
    }

    $('public-ip-label').textContent = state.publicIP ? `Public: ${state.publicIP}:${srv.port}` : 'Check Public IP';

    const isBusy = srv.status === 'running' || srv.status === 'starting' || srv.status === 'stopping';
    const isInstalling = srv.status === 'installing';
    $('btn-start').classList.toggle('hidden', isBusy || isInstalling);
    $('btn-start').disabled = !srv.eulaAccepted || !srv.hasServerJar;
    $('btn-stop').classList.toggle('hidden', srv.status !== 'running' && srv.status !== 'starting');
    $('btn-restart').classList.toggle('hidden', srv.status !== 'running');
    $('btn-kill').classList.toggle('hidden', !isBusy);

    const showProgress = isInstalling || Boolean(srv.setupPhase);
    $('banner-install').classList.toggle('hidden', !showProgress);
    if (showProgress) {
      $('install-phase').textContent = srv.setupPhase || 'Working…';
      const bar = $('install-bar');
      if (srv.setupTotal > 0) {
        const pct = Math.min(100, Math.round((srv.setupBytes / srv.setupTotal) * 100));
        $('install-bytes').textContent = `${formatBytes(srv.setupBytes)} / ${formatBytes(srv.setupTotal)} (${pct}%)`;
        bar.classList.remove('indeterminate');
        bar.style.width = `${pct}%`;
      } else if (srv.setupBytes > 0) {
        $('install-bytes').textContent = formatBytes(srv.setupBytes);
        bar.classList.add('indeterminate');
      } else {
        $('install-bytes').textContent = '';
        bar.classList.add('indeterminate');
      }
    }

    $('banner-eula').classList.toggle('hidden', srv.eulaAccepted || isInstalling);
    $('banner-auth-error').classList.toggle('hidden', !srv.authErrorHint);
    if (srv.authErrorHint) {
      $('auth-error-text').textContent = srv.authErrorHint;
    }
    $('banner-error').classList.toggle('hidden', !srv.errorMessage);
    if (srv.errorMessage) {
      $('error-text').textContent = srv.errorMessage;
      const hintEl = $('error-hint');
      if (srv.crashHint) {
        hintEl.textContent = `Diagnosis: ${srv.crashHint}`;
        hintEl.classList.remove('hidden');
      } else {
        hintEl.classList.add('hidden');
      }
    }
    renderSetupChecklist(srv);

    const canSend = srv.status === 'running' || srv.status === 'starting';
    $('console-input').disabled = !canSend;
    $('btn-send-cmd').disabled = !canSend;

    // Allow Delete even while running (Delete modal stops server safely first when confirmed).
    $('btn-delete-server').disabled = isInstalling;

    ensureLogStream(srv.id);
    if (state.activeTab === 'settings' && document.activeElement?.closest('#settings-form') == null) {
      syncSettingsForm();
    }
  }

  function closeLogStream() {
    if (state.logSource) {
      state.logSource.close();
      state.logSource = null;
    }
    state.logServerId = null;
  }

  function ensureLogStream(serverId) {
    if (state.logServerId === serverId && state.logSource) return;
    closeLogStream();
    state.logServerId = serverId;
    const output = $('console-output');
    output.replaceChildren();

    const src = new EventSource(`/api/servers/${encodeURIComponent(serverId)}/logs/stream`);
    state.logSource = src;
    src.onmessage = (ev) => {
      try {
        appendLogEntry(JSON.parse(ev.data));
      } catch (_) {}
    };
  }

  function appendLogEntry(entry) {
    const output = $('console-output');
    const row = document.createElement('div');
    row.className = `log-line ${entry.level || 'INFO'}`;

    const ts = document.createElement('span');
    ts.className = 'log-time';
    ts.textContent = entry.timestamp || '';

    const txt = document.createElement('span');
    txt.className = 'log-text';
    txt.textContent = entry.line || '';

    row.append(ts, txt);
    applyLogFilterToRow(row);
    output.appendChild(row);

    while (output.childElementCount > 1500) {
      output.firstElementChild.remove();
    }
    if ($('chk-autoscroll').checked) {
      output.scrollTop = output.scrollHeight;
    }
  }

  function switchTab(tabName) {
    state.activeTab = tabName;
    try { localStorage.setItem('minehost.activeTab', tabName); } catch (_) {}
    for (const btn of document.querySelectorAll('.tab')) {
      const active = btn.dataset.tab === tabName;
      btn.classList.toggle('active', active);
      btn.setAttribute('aria-selected', String(active));
    }
    for (const panel of document.querySelectorAll('.tab-panel')) {
      panel.classList.toggle('active', panel.id === `tab-${tabName}`);
    }
    if (state.syncPollTimer) {
      clearTimeout(state.syncPollTimer);
      state.syncPollTimer = null;
    }
    const srv = getSelectedServer();
    if (!srv) return;
    if (tabName === 'properties') {
      loadProperties(srv.id);
    } else if (tabName === 'players') {
      loadPlayers(srv.id);
    } else if (tabName === 'sync') {
      loadSync(srv.id, true, false);
      scheduleSyncPoll(srv.id);
    } else if (tabName === 'settings') {
      syncSettingsForm();
    }
  }

  function scheduleSyncPoll(serverId) {
    if (state.syncPollTimer) {
      clearTimeout(state.syncPollTimer);
      state.syncPollTimer = null;
    }
    state.syncPollTimer = setTimeout(async () => {
      if (state.activeTab !== 'sync' || state.selectedId !== serverId) return;
      if (!document.hidden && !state.syncPollBusy) {
        state.syncPollBusy = true;
        try {
          await loadSync(serverId, true, true);
        } finally {
          state.syncPollBusy = false;
        }
      }
      if (state.activeTab === 'sync' && state.selectedId === serverId) {
        scheduleSyncPoll(serverId);
      }
    }, 5000);
  }

  function formatDuration(sec) {
    if (!sec || sec < 0) return '0s';
    const h = Math.floor(sec / 3600);
    const m = Math.floor((sec % 3600) / 60);
    const s = sec % 60;
    if (h > 0) return `${h}h ${m}m`;
    if (m > 0) return `${m}m ${s}s`;
    return `${s}s`;
  }

  function renderOnlinePlayers(srv) {
    const box = $('list-online-players');
    if (!box) return;
    const stats = srv.stats || {};
    const players = stats.onlinePlayers || [];
    $('online-players-count').textContent = `${players.length} / ${stats.maxPlayers || 20}`;
    box.replaceChildren();
    if (srv.status !== 'running') {
      const p = document.createElement('p');
      p.className = 'muted-text';
      p.textContent = 'Start the server to see players connected in real time.';
      box.appendChild(p);
      return;
    }
    if (players.length === 0) {
      const p = document.createElement('p');
      p.className = 'muted-text';
      p.textContent = 'No players online right now.';
      box.appendChild(p);
      return;
    }
    for (const name of players) {
      const row = document.createElement('div');
      row.className = 'online-player-row';

      const left = document.createElement('span');
      left.className = 'online-player-name';
      const dot = document.createElement('span');
      dot.className = 'status-dot running';
      const label = document.createElement('span');
      label.textContent = name;
      left.append(dot, label);

      const actions = document.createElement('div');
      actions.className = 'online-player-actions';
      for (const [act, text, cls] of [
        ['op', 'OP', 'btn-secondary'],
        ['kick', 'Kick', 'btn-warning'],
        ['ban', 'Ban', 'btn-danger'],
      ]) {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = `btn ${cls} btn-sm`;
        b.textContent = text;
        b.addEventListener('click', () => runPlayerAction(act, name, ''));
        actions.appendChild(b);
      }

      row.append(left, actions);
      box.appendChild(row);
    }
  }

  // --- Cloud World Sync & Hand-off ---
  function setCloudBanner(boxId, dotId, textId, status, message) {
    const box = $(boxId);
    const dot = $(dotId);
    const text = $(textId);
    if (!box || !dot || !text) return;
    box.classList.remove('hidden', 'connected', 'disconnected', 'checking');
    dot.classList.remove('online', 'offline', 'error');
    if (status === 'connected') {
      box.classList.add('connected');
      dot.classList.add('online');
    } else if (status === 'disconnected') {
      box.classList.add('disconnected');
      dot.classList.add('error');
    } else if (status === 'checking') {
      box.classList.add('checking');
      dot.classList.add('offline');
    } else {
      dot.classList.add('offline');
    }
    text.textContent = message;
  }

  function applyLogFilterToRow(row) {
    const query = ($('console-search')?.value || '').trim().toLowerCase();
    const errorsOnly = Boolean($('chk-errors-only')?.checked);
    const txt = (row.textContent || '').toLowerCase();
    const isErr = row.classList.contains('ERROR') || row.classList.contains('WARN');
    const matchText = !query || txt.includes(query);
    const matchLevel = !errorsOnly || isErr;
    row.classList.toggle('filtered-out', !(matchText && matchLevel));
  }

  function applyLogFiltersAll() {
    for (const row of $('console-output').children) {
      applyLogFilterToRow(row);
    }
  }

  function renderSetupChecklist(srv) {
    const box = $('setup-checklist');
    const items = $('setup-checklist-items');
    if (!box || !items || !srv) return;
    let dismissed = false;
    try { dismissed = localStorage.getItem(`minehost.checklist.dismissed.${srv.id}`) === '1'; } catch (_) {}
    if (dismissed) {
      box.classList.add('hidden');
      return;
    }
    const cloudConnected = Boolean(state.cloudStatusMap?.[srv.id] === 'connected');
    const steps = [
      { label: 'EULA accepted', done: Boolean(srv.eulaAccepted), action: () => $('btn-accept-eula').click() },
      { label: srv.onlineMode ? 'Account Mode: Official' : 'Account Mode: TLauncher', done: true, action: () => switchTab('players') },
      { label: cloudConnected ? 'Cloud connected' : 'Connect Cloud (Koofr)', done: cloudConnected, action: () => switchTab('sync') },
      { label: 'Set TLauncher Auto-Launch', done: Boolean(state.hasAutoLaunch), action: () => openAutoLaunchModal() },
      { label: 'Share / Invite Friends', done: cloudConnected, action: () => switchTab('sync') },
    ];
    if (steps.every((s) => s.done)) {
      box.classList.add('hidden');
      return;
    }
    box.classList.remove('hidden');
    items.replaceChildren();
    for (const st of steps) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = `check-pill${st.done ? ' done' : ''}`;
      btn.textContent = `${st.done ? '✓' : '○'} ${st.label}`;
      btn.addEventListener('click', st.action);
      items.appendChild(btn);
    }
  }

  async function loadSnapshotsList(serverId) {
    const box = $('set-snapshots-list');
    if (!box) return;
    try {
      const data = await api(`/api/servers/${encodeURIComponent(serverId)}/snapshots`);
      const snaps = data.snapshots || [];
      box.replaceChildren();
      if (snaps.length === 0) {
        const empty = document.createElement('p');
        empty.className = 'player-empty';
        empty.textContent = 'No snapshots yet — click "Save Snapshot Now" above or wait for auto-backup.';
        box.appendChild(empty);
        return;
      }
      for (const s of snaps) {
        const row = document.createElement('div');
        row.className = 'roster-row';
        const info = document.createElement('div');
        info.className = 'roster-info';
        const title = document.createElement('strong');
        title.textContent = s.name;
        const sub = document.createElement('div');
        sub.className = 'roster-sub';
        sub.textContent = `${formatBytes(s.sizeBytes)} · ${new Date(s.createdAt).toLocaleString()}`;
        info.append(title, sub);
        const actions = document.createElement('div');
        actions.className = 'roster-actions';
        const restoreBtn = document.createElement('button');
        restoreBtn.type = 'button';
        restoreBtn.className = 'btn btn-primary btn-sm';
        restoreBtn.textContent = 'Restore';
        restoreBtn.addEventListener('click', async () => {
          if (!confirm(`Restore "${s.name}"?\n\nYour server will stop first if running, and your current world is backed up in .minehost-prev-backup/.`)) return;
          restoreBtn.disabled = true;
          try {
            await api(`/api/servers/${encodeURIComponent(serverId)}/snapshots/restore`, {
              method: 'POST',
              body: JSON.stringify({ name: s.name }),
            });
            toast(`Restored ${s.name}!`, 'success');
            await refreshServers();
          } catch (err) {
            toast(`Restore failed: ${err.message}`, 'error');
          } finally {
            restoreBtn.disabled = false;
          }
        });
        const delBtn = document.createElement('button');
        delBtn.type = 'button';
        delBtn.className = 'btn btn-danger btn-sm';
        delBtn.textContent = 'Delete';
        delBtn.addEventListener('click', async () => {
          if (!confirm(`Delete snapshot "${s.name}"?`)) return;
          try {
            await api(`/api/servers/${encodeURIComponent(serverId)}/snapshots/${encodeURIComponent(s.name)}`, { method: 'DELETE' });
            toast('Snapshot deleted', 'info');
            loadSnapshotsList(serverId);
            refreshServers();
          } catch (err) {
            toast(err.message, 'error');
          }
        });
        actions.append(restoreBtn, delBtn);
        row.append(info, actions);
        box.appendChild(row);
      }
    } catch (err) {
      box.textContent = `Could not load snapshots: ${err.message}`;
    }
  }

  function applyHeaderCloudPill(stateKind, label) {
    const pill = $('srv-cloud-badge');
    if (state.selectedId) {
      state.cloudStatusMap = state.cloudStatusMap || {};
      if (state.cloudStatusMap[state.selectedId] !== stateKind) {
        state.cloudStatusMap[state.selectedId] = stateKind;
        renderSidebar();
        const srv = getSelectedServer();
        if (srv) renderSetupChecklist(srv);
      }
    }
    if (!pill) return;
    pill.classList.remove('connected', 'disconnected');
    if (stateKind === 'connected') pill.classList.add('connected');
    if (stateKind === 'disconnected') pill.classList.add('disconnected');
    pill.textContent = label;
  }

  async function updateHeaderCloudBadge(serverId) {
    try {
      const v = await api(`/api/servers/${encodeURIComponent(serverId)}/sync?remote=true`);
      if (state.selectedId !== serverId) return;
      if (!v.provider || v.provider === 'none') {
        applyHeaderCloudPill('none', 'Cloud: Not Set Up');
      } else if (v.remoteError) {
        applyHeaderCloudPill('disconnected', 'Cloud: Not Connected');
      } else {
        applyHeaderCloudPill('connected', `Cloud: Connected (${v.provider})`);
      }
    } catch {
      if (state.selectedId === serverId) {
        applyHeaderCloudPill('disconnected', 'Cloud: Check Failed');
      }
    }
  }

  async function runServerCloudCheck(serverId, useFormValues) {
    setCloudBanner('sync-conn-banner', 'sync-conn-dot', 'sync-conn-text', 'checking', 'Checking cloud connection…');
    if (useFormValues) {
      setCloudBanner('sync-test-result', 'sync-test-dot', 'sync-test-text', 'checking', 'Testing cloud connection (read & write)…');
    }
    const body = useFormValues ? {
      provider: $('sync-provider').value,
      githubRepo: $('sync-gh-repo').value.trim(),
      githubToken: $('sync-gh-token').value.trim(),
      webdavUrl: $('sync-webdav-url').value.trim(),
      webdavUser: $('sync-webdav-user').value.trim(),
      webdavPass: $('sync-webdav-pass').value,
      folderPath: $('sync-folder-path').value.trim(),
    } : {};
    try {
      const res = await api(`/api/servers/${encodeURIComponent(serverId)}/sync/test`, {
        method: 'POST',
        body: JSON.stringify(body),
      });
      const msg = `Connected! ${res.message || 'Cloud read & write verified.'}`;
      setCloudBanner('sync-conn-banner', 'sync-conn-dot', 'sync-conn-text', 'connected', msg);
      setCloudBanner('sync-test-result', 'sync-test-dot', 'sync-test-text', 'connected', msg);
      applyHeaderCloudPill('connected', 'Cloud: Connected');
      toast('Cloud is connected!', 'success');
    } catch (err) {
      const msg = `Not connected: ${err.message}`;
      setCloudBanner('sync-conn-banner', 'sync-conn-dot', 'sync-conn-text', 'disconnected', msg);
      setCloudBanner('sync-test-result', 'sync-test-dot', 'sync-test-text', 'disconnected', msg);
      applyHeaderCloudPill('disconnected', 'Cloud: Not Connected');
      toast(`Cloud not connected: ${err.message}`, 'error');
    }
  }

  function toggleSyncProviderFields() {
    const prov = $('sync-provider').value;
    $('sync-fields-github').classList.toggle('hidden', prov !== 'github');
    $('sync-fields-webdav').classList.toggle('hidden', prov !== 'webdav');
    $('sync-fields-folder').classList.toggle('hidden', prov !== 'folder');
  }

  async function loadSync(serverId, checkRemote = true, rosterOnly = false) {
    try {
      const v = await api(`/api/servers/${encodeURIComponent(serverId)}/sync?remote=${checkRemote}`);
      if (!rosterOnly) {
        $('sync-provider').value = v.provider || 'none';
        $('sync-hostname').value = v.hostName || '';
        $('sync-mc-user').value = v.minecraftUsername || '';
        $('sync-gh-repo').value = v.githubRepo || '';
        $('sync-gh-token').value = '';
        $('sync-gh-token').placeholder = v.hasGithubToken ? 'Saved (leave blank to keep)' : 'GitHub token (repo scope)';
        $('sync-webdav-url').value = v.webdavUrl || '';
        $('sync-webdav-user').value = v.webdavUser || '';
        $('sync-webdav-pass').value = '';
        $('sync-webdav-pass').placeholder = v.hasWebdavPass ? 'Saved (leave blank to keep)' : 'App password';
        $('sync-folder-path').value = v.folderPath || '';
        $('sync-auto-pull').checked = Boolean(v.autoPullOnAppOpen);
        $('sync-auto-push').checked = Boolean(v.autoPushOnAppClose);
        $('sync-stop-empty').checked = Boolean(v.stopOnlyIfEmpty);
        $('sync-include-addons').checked = Boolean(v.includeAddons);
        $('sync-backup-interval').value = String(v.cloudBackupIntervalMin ?? 0);
        toggleSyncProviderFields();
      }

      const line = $('sync-status-line');
      line.className = 'update-status-line';
      const pct = Math.max(0, Math.min(100, v.progressPct || 0));
      updateCloudProgressUI(v);
      if (v.busy) {
        line.classList.add('error');
        line.textContent = `⏳ Do NOT shut down or close your laptop yet — ${v.phase || 'syncing world to cloud…'} (${pct}%)`;
        setCloudBanner('sync-conn-banner', 'sync-conn-dot', 'sync-conn-text', 'checking', `Pushing to cloud… ${pct}% (${v.phase || 'working'}).`);
      } else if (v.remoteError) {
        line.classList.add('error');
        line.textContent = `Cloud check error: ${v.remoteError}`;
        setCloudBanner('sync-conn-banner', 'sync-conn-dot', 'sync-conn-text', 'disconnected', `Not connected: ${v.remoteError}`);
        applyHeaderCloudPill('disconnected', 'Cloud: Not Connected');
      } else if (v.provider === 'none' || !v.provider) {
        line.textContent = 'Choose a provider below (Koofr / WebDAV recommended — 10 GB Free) and click Save Sync Settings.';
        setCloudBanner('sync-conn-banner', 'sync-conn-dot', 'sync-conn-text', 'none', 'Cloud not set up yet — follow Steps 1–4 below, then click Check Cloud Connection.');
        applyHeaderCloudPill('none', 'Cloud: Not Set Up');
      } else if (!v.remoteLock) {
        line.textContent = `Configured (${v.provider}). No world pushed yet — click "Release Host & Push World" to upload Rev #1.`;
        setCloudBanner('sync-conn-banner', 'sync-conn-dot', 'sync-conn-text', 'connected', `Cloud connected (${v.provider}) — ready to push your first world!`);
        applyHeaderCloudPill('connected', `Cloud: Connected (${v.provider})`);
      } else {
        const lk = v.remoteLock;
        const sizeMB = ((lk.sizeBytes || 0) / (1024 * 1024)).toFixed(1);
        const when = lk.updatedAt ? new Date(lk.updatedAt).toLocaleString() : '';
        setCloudBanner('sync-conn-banner', 'sync-conn-dot', 'sync-conn-text', 'connected', `Cloud connected (${v.provider}) · Last updated ${when}`);
        applyHeaderCloudPill('connected', `Cloud: Connected (${v.provider})`);
        if (lk.status === 'active' && lk.machineId !== v.machineId) {
          line.classList.add('error');
          if (v.staleHost) {
            line.textContent = `⚠ Host ${lk.hostName} appears offline (possible power cut). Last pushed backup: Rev #${lk.revision} (${sizeMB} MB · ${when}). Click "Force Take Over" to resume.`;
          } else {
            line.textContent = `Locked: currently hosted by ${lk.hostName} (Rev #${lk.revision}, ${sizeMB} MB · ${when}).`;
          }
        } else if (lk.status === 'released') {
          line.classList.add('available');
          line.textContent = `Ready to take over! Rev #${lk.revision} (${sizeMB} MB) released by ${lk.hostName} at ${when} · Local Rev #${v.localRevision || 0}`;
        } else {
          line.classList.add('available');
          line.textContent = `Active on this PC (${lk.hostName}) · Rev #${lk.revision} (${sizeMB} MB) · ${when}`;
        }
      }
      renderSyncMembers(serverId, v);
    } catch (err) {
      if (!rosterOnly) {
        toast(`Sync status failed: ${err.message}`, 'error');
      }
    }
  }

  function renderSyncMembers(serverId, view) {
    const box = $('sync-members-list');
    if (!box) return;
    box.replaceChildren();
    const members = view.members || [];
    if (members.length === 0) {
      const empty = document.createElement('p');
      empty.className = 'player-empty';
      empty.textContent = view.provider && view.provider !== 'none'
        ? 'No friends registered yet — click "Refresh Roster" or generate an invite below.'
        : 'Configure Cloud Sync and share an invite code to see friends here.';
      box.appendChild(empty);
      return;
    }

    const canManage = view.isOwner || view.localRole === 'admin';
    for (const m of members) {
      const row = document.createElement('div');
      row.className = 'roster-row';

      const info = document.createElement('div');
      info.className = 'roster-info';

      const top = document.createElement('div');
      top.className = 'roster-title';

      const dot = document.createElement('span');
      dot.className = `presence-dot ${m.online ? 'online' : 'offline'}`;
      top.appendChild(dot);

      const name = document.createElement('strong');
      name.textContent = m.hostName + (m.machineId === view.machineId ? ' (You)' : '');
      top.appendChild(name);

      const roleBadge = document.createElement('span');
      roleBadge.className = `role-badge role-${m.role || 'cohost'}`;
      roleBadge.textContent = (m.role || 'cohost').toUpperCase();
      top.appendChild(roleBadge);

      if (m.isHosting) {
        const hostBadge = document.createElement('span');
        hostBadge.className = 'role-badge role-hosting';
        hostBadge.textContent = 'HOSTING';
        top.appendChild(hostBadge);
      }

      info.appendChild(top);

      const sub = document.createElement('div');
      sub.className = 'roster-sub';
      const parts = [];
      parts.push(m.online ? 'Online' : 'Offline');
      if (m.minecraftUsername) parts.push(`MC: ${m.minecraftUsername}`);
      if (m.serverRunning) parts.push(`${m.playersOnline || 0} playing`);
      if (m.lastSeenAt) parts.push(`Seen ${new Date(m.lastSeenAt).toLocaleTimeString()}`);
      sub.textContent = parts.join(' · ');
      info.appendChild(sub);

      if (m.isHosting && m.joinAddress) {
        const addrBtn = document.createElement('button');
        addrBtn.type = 'button';
        addrBtn.className = 'copy-chip';
        addrBtn.style.marginTop = '4px';
        addrBtn.textContent = `Join: ${m.joinAddress}`;
        addrBtn.addEventListener('click', () => copyText(m.joinAddress, 'Join address copied!'));
        info.appendChild(addrBtn);
      }

      row.appendChild(info);

      if (canManage && m.role !== 'owner' && m.machineId !== view.machineId) {
        const actions = document.createElement('div');
        actions.className = 'roster-actions';
        const changeRole = async (newRole, label) => {
          try {
            const updated = await api(`/api/servers/${encodeURIComponent(serverId)}/sync/members/${encodeURIComponent(m.machineId)}/role`, {
              method: 'POST',
              body: JSON.stringify({ role: newRole }),
            });
            toast(`${m.hostName} updated to ${label}`, 'success');
            renderSyncMembers(serverId, updated);
          } catch (err) {
            toast(err.message, 'error');
          }
        };
        if (m.role !== 'admin' && view.isOwner) {
          const b = document.createElement('button');
          b.type = 'button';
          b.className = 'chip-btn';
          b.textContent = 'Make Admin';
          b.addEventListener('click', () => changeRole('admin', 'Admin'));
          actions.appendChild(b);
        }
        if (m.role !== 'cohost') {
          const b = document.createElement('button');
          b.type = 'button';
          b.className = 'chip-btn';
          b.textContent = 'Co-Host';
          b.addEventListener('click', () => changeRole('cohost', 'Co-Host'));
          actions.appendChild(b);
        }
        if (m.role !== 'player') {
          const b = document.createElement('button');
          b.type = 'button';
          b.className = 'chip-btn';
          b.textContent = 'Player';
          b.addEventListener('click', () => changeRole('player', 'Player'));
          actions.appendChild(b);
        }
        if (m.role !== 'revoked' && view.isOwner) {
          const b = document.createElement('button');
          b.type = 'button';
          b.className = 'btn btn-danger btn-sm';
          b.textContent = 'Revoke';
          b.addEventListener('click', () => changeRole('revoked', 'Revoked'));
          actions.appendChild(b);
        }
        row.appendChild(actions);
      }

      box.appendChild(row);
    }
  }

  // --- Players & Verification ---
  function applyVerificationInfo(info) {
    $('verify-online-mode').checked = Boolean(info.onlineMode);
    $('verify-whitelist').checked = Boolean(info.whitelistEnabled);
    $('verify-secure-profile').checked = Boolean(info.enforceSecureProfile);
    $('verify-offline-warning').classList.toggle('hidden', Boolean(info.onlineMode));

    const wl = info.whitelist || [];
    const ops = info.ops || [];
    const banned = info.banned || [];

    $('whitelist-count').textContent = String(wl.length);
    $('ops-count').textContent = String(ops.length);
    $('banned-count').textContent = String(banned.length);

    renderPlayerList('list-whitelist', wl, 'whitelist-remove', 'Remove', 'No whitelisted players yet.');
    renderPlayerList('list-ops', ops, 'deop', 'Revoke OP', 'No admins (OPs) yet.');
    renderPlayerList('list-banned', banned, 'pardon', 'Unban', 'No banned players.');
  }

  async function loadPlayers(serverId) {
    try {
      const info = await api(`/api/servers/${encodeURIComponent(serverId)}/players`);
      applyVerificationInfo(info);
    } catch (err) {
      toast(`Failed to load player lists: ${err.message}`, 'error');
    }
  }

  function renderPlayerList(containerId, entries, removeAction, removeLabel, emptyText) {
    const box = $(containerId);
    box.replaceChildren();
    if (entries.length === 0) {
      const empty = document.createElement('p');
      empty.className = 'player-empty';
      empty.textContent = emptyText;
      box.appendChild(empty);
      return;
    }
    for (const p of entries) {
      const row = document.createElement('div');
      row.className = 'player-row';

      const info = document.createElement('div');
      info.className = 'player-row-info';

      const name = document.createElement('strong');
      name.className = 'player-row-name';
      name.textContent = p.name;
      info.appendChild(name);

      const metaParts = [];
      if (p.reason) metaParts.push(p.reason);
      if (p.uuid) metaParts.push(p.uuid.slice(0, 13) + '…');
      if (metaParts.length > 0) {
        const meta = document.createElement('span');
        meta.className = 'player-row-meta';
        meta.textContent = metaParts.join(' · ');
        meta.title = p.uuid || p.reason || '';
        info.appendChild(meta);
      }

      const actions = document.createElement('div');
      actions.className = 'player-row-actions';
      const rmBtn = document.createElement('button');
      rmBtn.type = 'button';
      rmBtn.className = 'btn btn-ghost btn-sm';
      rmBtn.textContent = removeLabel;
      rmBtn.addEventListener('click', () => runPlayerAction(removeAction, p.name, ''));
      actions.appendChild(rmBtn);

      row.append(info, actions);
      box.appendChild(row);
    }
  }

  async function runPlayerAction(action, username, reason) {
    const srv = getSelectedServer();
    if (!srv) return false;
    try {
      const info = await api(`/api/servers/${encodeURIComponent(srv.id)}/players/${encodeURIComponent(action)}`, {
        method: 'POST',
        body: JSON.stringify({ username, reason }),
      });
      applyVerificationInfo(info);
      toast(info.message || `Updated player "${username}"`, info.pending ? 'warn' : 'success');
      if (info.pending) {
        setTimeout(() => loadPlayers(srv.id), 1500);
      }
      return true;
    } catch (err) {
      toast(err.message, 'error');
      return false;
    }
  }

  // --- Properties ---
  async function loadProperties(serverId) {
    try {
      const data = await api(`/api/servers/${encodeURIComponent(serverId)}/properties`);
      state.properties = data.properties || {};
      renderPropertiesForm();
    } catch (err) {
      toast(`Failed to load properties: ${err.message}`, 'error');
    }
  }

  function renderPropertiesForm() {
    const grid = $('props-grid');
    grid.replaceChildren();

    for (const def of PROPERTY_DEFS) {
      const val = state.properties[def.key] ?? '';
      const card = document.createElement('div');
      card.className = `prop-card${def.type === 'bool' ? ' prop-toggle' : ''}`;

      const labelWrap = document.createElement('div');
      const label = document.createElement('label');
      label.htmlFor = `prop-${def.key}`;
      label.textContent = def.label;
      labelWrap.appendChild(label);
      if (def.hint) {
        const hint = document.createElement('small');
        hint.textContent = def.hint;
        hint.style.display = 'block';
        labelWrap.appendChild(hint);
      }

      let input;
      if (def.type === 'bool') {
        input = document.createElement('input');
        input.type = 'checkbox';
        input.checked = val === 'true';
      } else if (def.type === 'select') {
        input = document.createElement('select');
        for (const optVal of def.options) {
          const opt = document.createElement('option');
          opt.value = optVal;
          opt.textContent = optVal;
          if (optVal === val) opt.selected = true;
          input.appendChild(opt);
        }
      } else {
        input = document.createElement('input');
        input.type = def.type;
        if (def.min != null) input.min = String(def.min);
        if (def.max != null) input.max = String(def.max);
        input.value = val;
      }
      input.id = `prop-${def.key}`;
      input.dataset.propKey = def.key;

      card.append(labelWrap, input);
      grid.appendChild(card);
    }

    const extraKeys = Object.keys(state.properties)
      .filter((k) => !KNOWN_PROP_KEYS.has(k))
      .sort();
    $('raw-props-count').textContent = String(extraKeys.length);

    const rawList = $('raw-props-list');
    rawList.replaceChildren();
    for (const key of extraKeys) {
      const row = document.createElement('label');
      row.className = 'raw-prop-row';
      const name = document.createElement('span');
      name.textContent = key;
      const input = document.createElement('input');
      input.type = 'text';
      input.value = state.properties[key] ?? '';
      input.dataset.propKey = key;
      row.append(name, input);
      rawList.appendChild(row);
    }
  }

  function syncSettingsForm() {
    const srv = getSelectedServer();
    if (!srv) return;
    $('set-name').value = srv.name;
    $('set-port').value = String(srv.port);
    $('set-mem-range').value = String(srv.memoryMB);
    $('set-mem-label').textContent = `${srv.memoryMB} MB`;
    $('set-jvm-args').value = srv.extraJvmArgs || '';
    if ($('set-auto-restart')) $('set-auto-restart').value = srv.autoRestartTime || '';
    const iconEl = $('set-icon-preview');
    const rmIconBtn = $('btn-remove-server-icon');
    if (iconEl) {
      if (srv.hasIcon) {
        iconEl.src = `/api/servers/${encodeURIComponent(srv.id)}/icon?t=${Date.now()}`;
        iconEl.classList.remove('hidden');
        if (rmIconBtn) rmIconBtn.classList.remove('hidden');
      } else {
        iconEl.classList.add('hidden');
        if (rmIconBtn) rmIconBtn.classList.add('hidden');
      }
    }
    loadSnapshotsList(srv.id);
    $('set-dir').textContent = srv.dir;
    const wDir = srv.worldDir || `${srv.dir}/world`;
    $('set-world-dir').textContent = wDir;
    if ($('set-cloud-world-link')) $('set-cloud-world-link').textContent = wDir;
    const snapCount = srv.snapshotCount || 0;
    $('set-snap-dir').textContent = `${srv.snapshotsDir || `${srv.dir}/.minehost-autosaves`} (${snapCount} saved)`;
    $('set-last-saved').textContent = srv.lastSavedAt
      ? `${new Date(srv.lastSavedAt).toLocaleString()} (auto-flushes every 1 min while running)`
      : 'Waiting for first save (auto-flushes every 1 min while running)';
    $('set-dir-size').textContent = formatBytes(srv.dirSizeBytes);
    if ($('set-cloud-freq-tip')) {
      const mb = (srv.dirSizeBytes || 0) / (1024 * 1024);
      let rec = '1–5 min';
      if (mb > 150) rec = '15–30 min';
      else if (mb > 50) rec = '10–15 min';
      else if (mb > 25) rec = '5–10 min';
      $('set-cloud-freq-tip').textContent = `Current size: ${mb.toFixed(1)} MB · Recommended: ${rec}. Larger maps require more minutes for lag-free play.`;
    }
    $('set-java-path').textContent = srv.javaPath || `Auto (Java ${srv.javaMajor})`;
  }

  // --- Auto Launch Modal ---
  async function openAutoLaunchModal() {
    const srvSelect = $('auto-server-select');
    srvSelect.replaceChildren();
    if (state.servers.length === 0) {
      const opt = document.createElement('option');
      opt.value = '';
      opt.textContent = 'Create a server first…';
      srvSelect.appendChild(opt);
    } else {
      for (const s of state.servers) {
        const opt = document.createElement('option');
        opt.value = s.id;
        opt.textContent = `${s.name} (${s.joinLocal})`;
        if (s.id === state.selectedId) opt.selected = true;
        srvSelect.appendChild(opt);
      }
    }
    const sel = getSelectedServer();
    $('auto-address-input').value = sel ? sel.joinLocal : 'localhost:25565';
    setAutoLaunchMode(state.autoMode);
    $('modal-autolaunch').showModal();
    await Promise.all([loadInstalledApps(), refreshAutoLaunchRules()]);
  }

  function setAutoLaunchMode(mode) {
    state.autoMode = mode;
    $('auto-tab-app').classList.toggle('active', mode === 'app');
    $('auto-tab-app').setAttribute('aria-selected', String(mode === 'app'));
    $('auto-tab-address').classList.toggle('active', mode === 'address');
    $('auto-tab-address').setAttribute('aria-selected', String(mode === 'address'));
    $('auto-panel-app').classList.toggle('hidden', mode !== 'app');
    $('auto-panel-address').classList.toggle('hidden', mode !== 'address');
  }

  async function loadInstalledApps() {
    try {
      const data = await api('/api/apps');
      state.installedApps = data.apps || [];
      renderInstalledApps();
    } catch (err) {
      toast(`Failed to scan apps: ${err.message}`, 'error');
    }
  }

  function renderInstalledApps() {
    const q = $('auto-app-search').value.trim().toLowerCase();
    const list = $('auto-app-list');
    list.replaceChildren();
    const selectedProc = $('auto-app-process').value.trim().toLowerCase();

    const filtered = state.installedApps.filter(
      (a) => !q || a.name.toLowerCase().includes(q) || a.processName.toLowerCase().includes(q)
    );
    if (filtered.length === 0) {
      const empty = document.createElement('div');
      empty.className = 'muted-text';
      empty.style.padding = '8px';
      empty.textContent = 'No matching apps found. You can type a process name manually below.';
      list.appendChild(empty);
      return;
    }

    for (const app of filtered) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = `app-pick-btn${selectedProc === app.processName.toLowerCase() ? ' selected' : ''}`;
      btn.addEventListener('click', () => {
        $('auto-app-name').value = app.name;
        $('auto-app-process').value = app.processName;
        $('auto-app-exec').value = app.execPath || '';
        renderInstalledApps();
      });

      const name = document.createElement('span');
      name.className = 'app-pick-name';
      name.textContent = app.name;

      const proc = document.createElement('span');
      proc.className = 'app-pick-proc';
      proc.textContent = app.processName;

      btn.append(name, proc);
      if (app.running) {
        const tag = document.createElement('span');
        tag.className = 'app-running-tag';
        tag.textContent = 'RUNNING NOW';
        btn.appendChild(tag);
      }
      list.appendChild(btn);
    }
  }

  async function refreshAutoLaunchRules() {
    try {
      const data = await api('/api/autolaunch');
      $('chk-login-autostart').checked = Boolean(data.loginAutostart);
      const list = $('autolaunch-rules-list');
      list.replaceChildren();
      const rules = data.rules || [];
      if (rules.length === 0) {
        const empty = document.createElement('p');
        empty.className = 'muted-text';
        empty.textContent = 'No auto-launch rules yet. Pick an app or enter a Minecraft address above.';
        list.appendChild(empty);
        return;
      }

      for (const r of rules) {
        const row = document.createElement('div');
        row.className = 'rule-row';

        const info = document.createElement('div');
        info.className = 'rule-info';

        const title = document.createElement('div');
        title.className = 'rule-title';
        const label = r.mode === 'app'
          ? `App: ${r.appName} → ${r.serverName || r.serverId}`
          : `Address: ${r.address} → ${r.serverName || r.serverId}`;
        title.appendChild(document.createTextNode(label));

        const stateChip = document.createElement('span');
        stateChip.className = `status-badge ${r.activeState}`;
        stateChip.textContent = r.activeState;
        title.appendChild(stateChip);
        info.appendChild(title);

        const meta = document.createElement('div');
        meta.className = 'rule-meta';
        if (r.mode === 'app') {
          meta.textContent = `Watches process: ${r.processName}`;
        } else {
          meta.textContent = r.wakeOnPing ? 'Wakes on server list ping or join' : 'Wakes when player clicks Join';
        }
        if (r.lastTriggered) {
          meta.textContent += ` · Last triggered ${new Date(r.lastTriggered).toLocaleString()}`;
        }
        info.appendChild(meta);

        if (r.lastError) {
          const errDiv = document.createElement('div');
          errDiv.className = 'rule-err';
          errDiv.textContent = r.lastError;
          info.appendChild(errDiv);
        }

        const actions = document.createElement('div');
        actions.className = 'rule-actions';
        if (r.mode === 'app') {
          const launchBtn = document.createElement('button');
          launchBtn.type = 'button';
          launchBtn.className = 'btn btn-primary btn-sm';
          launchBtn.textContent = 'Launch Both';
          launchBtn.title = `Start ${r.appName} and ${r.serverName || r.serverId} together`;
          launchBtn.addEventListener('click', async () => {
            try {
              await api(`/api/autolaunch/${encodeURIComponent(r.id)}/launch`, { method: 'POST' });
              toast(`Launching ${r.appName} + ${r.serverName || r.serverId}!`, 'success');
              refreshServers();
              refreshAutoLaunchRules();
            } catch (err) {
              toast(err.message, 'error');
            }
          });
          actions.appendChild(launchBtn);
        }
        const toggleBtn = document.createElement('button');
        toggleBtn.type = 'button';
        toggleBtn.className = 'btn btn-secondary btn-sm';
        toggleBtn.textContent = r.enabled ? 'Pause' : 'Enable';
        toggleBtn.addEventListener('click', async () => {
          try {
            await api(`/api/autolaunch/${encodeURIComponent(r.id)}/toggle`, {
              method: 'POST',
              body: JSON.stringify({ enabled: !r.enabled }),
            });
            refreshAutoLaunchRules();
          } catch (err) {
            toast(err.message, 'error');
          }
        });

        const delBtn = document.createElement('button');
        delBtn.type = 'button';
        delBtn.className = 'btn btn-ghost btn-sm';
        delBtn.textContent = 'Remove';
        delBtn.addEventListener('click', async () => {
          try {
            await api(`/api/autolaunch/${encodeURIComponent(r.id)}`, { method: 'DELETE' });
            toast('Removed auto-launch rule', 'success');
            refreshAutoLaunchRules();
          } catch (err) {
            toast(err.message, 'error');
          }
        });

        actions.append(toggleBtn, delBtn);
        row.append(info, actions);
        list.appendChild(row);
      }
    } catch (err) {
      toast(err.message, 'error');
    }
  }

  // --- Catalog versions loader ---
  async function loadCatalogVersions() {
    const seq = ++state.versionsRequestSeq;
    const type = document.querySelector('input[name="create-type"]:checked')?.value || 'paper';
    const snapshots = $('create-snapshots').checked;
    const select = $('create-version');
    select.innerHTML = '';
    const loadingOpt = document.createElement('option');
    loadingOpt.value = '';
    loadingOpt.textContent = 'Loading versions…';
    select.appendChild(loadingOpt);
    select.disabled = true;

    try {
      const data = await api(`/api/catalog/versions?type=${encodeURIComponent(type)}&snapshots=${snapshots}`);
      if (seq !== state.versionsRequestSeq) return;
      select.replaceChildren();
      const versions = data.versions || [];
      if (versions.length === 0) {
        const opt = document.createElement('option');
        opt.value = '';
        opt.textContent = 'No versions available';
        select.appendChild(opt);
        return;
      }
      for (const v of versions) {
        const opt = document.createElement('option');
        opt.value = v.id;
        opt.textContent = v.stable ? v.id : `${v.id} (snapshot/pre)`;
        select.appendChild(opt);
      }
      select.disabled = false;
    } catch (err) {
      if (seq !== state.versionsRequestSeq) return;
      select.replaceChildren();
      const opt = document.createElement('option');
      opt.value = '';
      opt.textContent = `Error: ${err.message}`;
      select.appendChild(opt);
    }
  }

  // --- Java Manager ---
  async function refreshJavaModal() {
    try {
      const data = await api('/api/java');
      const runtimes = data.runtimes || [];
      const install = data.install || {};
      const supported = data.supported || [25, 21, 17, 11, 8];

      const banner = $('java-progress-banner');
      banner.classList.toggle('hidden', !install.active);
      if (install.active) {
        $('java-progress-phase').textContent = install.phase || `Installing Java ${install.major}…`;
        const bar = $('java-progress-bar');
        if (install.total > 0) {
          const pct = Math.min(100, Math.round((install.downloaded / install.total) * 100));
          $('java-progress-bytes').textContent = `${formatBytes(install.downloaded)} / ${formatBytes(install.total)} (${pct}%)`;
          bar.classList.remove('indeterminate');
          bar.style.width = `${pct}%`;
        } else {
          $('java-progress-bytes').textContent = install.downloaded > 0 ? formatBytes(install.downloaded) : '';
          bar.classList.add('indeterminate');
        }
      }

      $('java-error-banner').classList.toggle('hidden', !install.error);
      if (install.error) $('java-error-text').textContent = install.error;

      const list = $('java-installed-list');
      list.replaceChildren();
      if (runtimes.length === 0) {
        const empty = document.createElement('p');
        empty.className = 'muted-text';
        empty.textContent = 'No Java runtimes detected yet. Download one below or let server creation install it automatically.';
        list.appendChild(empty);
      } else {
        for (const rt of runtimes) {
          const row = document.createElement('div');
          row.className = 'java-row';

          const info = document.createElement('div');
          info.className = 'java-row-info';

          const title = document.createElement('div');
          title.className = 'java-row-title';
          title.textContent = `Java ${rt.major}`;
          const ver = document.createElement('span');
          ver.className = 'meta-chip';
          ver.textContent = `${rt.versionRaw} · ${rt.source}`;
          title.appendChild(ver);

          const p = document.createElement('div');
          p.className = 'java-row-path';
          p.textContent = rt.path;
          p.title = rt.path;

          info.append(title, p);
          row.appendChild(info);

          if (rt.managed) {
            const rmBtn = document.createElement('button');
            rmBtn.type = 'button';
            rmBtn.className = 'btn btn-ghost btn-sm';
            rmBtn.textContent = 'Remove';
            rmBtn.addEventListener('click', async () => {
              try {
                await api(`/api/java/${rt.major}`, { method: 'DELETE' });
                toast(`Removed managed Java ${rt.major}`, 'success');
                refreshJavaModal();
              } catch (err) {
                toast(err.message, 'error');
              }
            });
            row.appendChild(rmBtn);
          }
          list.appendChild(row);
        }
      }

      const grid = $('java-download-grid');
      grid.replaceChildren();
      for (const major of supported) {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'btn btn-secondary btn-sm';
        btn.disabled = Boolean(install.active);
        btn.textContent = `Install Java ${major}`;
        btn.addEventListener('click', async () => {
          try {
            await api('/api/java/install', {
              method: 'POST',
              body: JSON.stringify({ major }),
            });
            toast(`Downloading Temurin Java ${major}…`);
            refreshJavaModal();
          } catch (err) {
            toast(err.message, 'error');
          }
        });
        grid.appendChild(btn);
      }

      if (install.active && !state.javaPollTimer) {
        state.javaPollTimer = setInterval(refreshJavaModal, 700);
      } else if (!install.active && state.javaPollTimer) {
        clearInterval(state.javaPollTimer);
        state.javaPollTimer = null;
      }
    } catch (err) {
      toast(`Java check failed: ${err.message}`, 'error');
    }
  }

  function openCreateModal() {
    $('modal-create').showModal();
    loadCatalogVersions();
    loadLocalWorldsIntoSelect();
    setTimeout(() => $('create-name').focus(), 40);
  }

  async function fetchLocalWorlds() {
    const data = await api('/api/worlds/local');
    return data.worlds || [];
  }

  async function loadLocalWorldsIntoSelect() {
    const sel = $('create-local-world');
    if (!sel) return;
    const prev = sel.value;
    try {
      const worlds = await fetchLocalWorlds();
      sel.replaceChildren();
      const def = document.createElement('option');
      def.value = '';
      def.textContent = worlds.length ? 'Generate a brand-new world' : 'No TLauncher worlds found (creates new world)';
      sel.appendChild(def);
      for (const w of worlds) {
        const opt = document.createElement('option');
        opt.value = w.path;
        const mb = ((w.sizeBytes || 0) / (1024 * 1024)).toFixed(1);
        const ver = w.mcVersion ? ` · ${w.mcVersion}` : '';
        opt.textContent = `${w.levelName}${ver} (${mb} MB · ${w.source})`;
        sel.appendChild(opt);
      }
      if (prev) sel.value = prev;
    } catch {
      // Keep default option silently.
    }
  }

  async function scanLocalWorldsForServer(serverId) {
    const box = $('local-worlds-list');
    if (!box) return;
    box.replaceChildren();
    const loading = document.createElement('p');
    loading.className = 'player-empty';
    loading.textContent = 'Scanning laptop for TLauncher / Minecraft worlds…';
    box.appendChild(loading);
    try {
      const worlds = await fetchLocalWorlds();
      box.replaceChildren();
      if (worlds.length === 0) {
        const empty = document.createElement('p');
        empty.className = 'player-empty';
        empty.textContent = 'No singleplayer worlds found in .minecraft/saves, TLauncher, Prism, or MultiMC.';
        box.appendChild(empty);
        return;
      }
      for (const w of worlds) {
        const row = document.createElement('div');
        row.className = 'roster-row';

        const info = document.createElement('div');
        info.className = 'roster-info';

        const title = document.createElement('div');
        title.className = 'roster-title';
        const strong = document.createElement('strong');
        strong.textContent = w.levelName;
        title.appendChild(strong);
        if (w.mcVersion) {
          const b = document.createElement('span');
          b.className = 'meta-chip';
          b.textContent = w.mcVersion;
          title.appendChild(b);
        }
        if (w.gameMode) {
          const g = document.createElement('span');
          g.className = 'meta-chip';
          g.textContent = w.gameMode;
          title.appendChild(g);
        }
        info.appendChild(title);

        const sub = document.createElement('div');
        sub.className = 'roster-sub';
        const dims = ['Overworld'];
        if (w.hasNether) dims.push('Nether');
        if (w.hasEnd) dims.push('End');
        const mb = ((w.sizeBytes || 0) / (1024 * 1024)).toFixed(1);
        const when = w.lastPlayed ? new Date(w.lastPlayed).toLocaleDateString() : '';
        sub.textContent = `${w.source} · ${mb} MB · ${dims.join(', ')}${when ? ` · Played ${when}` : ''}`;
        info.appendChild(sub);

        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'btn btn-primary btn-sm';
        btn.textContent = 'Use This World';
        btn.addEventListener('click', async () => {
          if (!confirm(`Copy "${w.levelName}" into this server?\n\nYour original TLauncher world will stay untouched. Any existing server world is backed up to .minehost-prev-backup/. Stop the server first.`)) {
            return;
          }
          btn.disabled = true;
          try {
            await api(`/api/servers/${encodeURIComponent(serverId)}/worlds/import-local`, {
              method: 'POST',
              body: JSON.stringify({ worldPath: w.path }),
            });
            toast(`Imported "${w.levelName}"! Start the server to play it.`, 'success');
          } catch (err) {
            toast(`Import failed: ${err.message}`, 'error');
          } finally {
            btn.disabled = false;
          }
        });

        row.appendChild(info);
        row.appendChild(btn);
        box.appendChild(row);
      }
    } catch (err) {
      box.replaceChildren();
      const p = document.createElement('p');
      p.className = 'player-empty';
      p.textContent = `Scan failed: ${err.message}`;
      box.appendChild(p);
    }
  }

  function copyText(text, label) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(
        () => toast(`Copied ${label}: ${text}`, 'success'),
        () => toast(text)
      );
    } else {
      toast(text);
    }
  }

  async function installDesktopShortcut() {
    try {
      const data = await api('/api/app/install-shortcut', { method: 'POST' });
      toast(`Shortcut installed: ${data.location}`, 'success');
    } catch (err) {
      toast(`Could not create shortcut: ${err.message}`, 'error');
    }
  }

  // --- First-Run Feature Tour & What's New Update Walkthrough ---
  const FULL_FEATURE_TOUR = [
    {
      version: '1.0.0',
      badge: '1. Create & Host Servers',
      title: 'Host Vanilla, Paper & Fabric in Minutes',
      description: 'Click "New Server" to download the server JAR and exact Eclipse Temurin Java runtime automatically — zero manual setup.',
      bullets: [
        'Supports Official Minecraft and TLauncher (Offline Mode).',
        'Auto-imports existing singleplayer worlds from your laptop without deleting the originals.',
        'Uploads any image as your 64×64 server-icon.png in Settings.',
      ],
      onEnter: () => {},
    },
    {
      version: '1.1.0',
      badge: '2. Auto Launch',
      title: 'Start Server Automatically With TLauncher',
      description: 'Link TLauncher (or any app on your laptop) so opening the game starts your server automatically — and closing it saves & pushes your world.',
      bullets: [
        'Launch by App: detects TLauncher (even inside javaw.exe) & Store apps.',
        'Launch by Address: wakes your server when Minecraft connects.',
        'Includes one-click "Launch Both" and desktop notifications.',
      ],
      onEnter: () => {},
    },
    {
      version: '1.3.0',
      badge: '3. Players, Verification & Live Stats',
      title: 'Manage Players, Admins & Live Performance',
      description: 'See CPU, RAM, uptime, TPS, and every currently online player right in the server header and Players & Verify tab.',
      bullets: [
        '1-click Whitelist, Grant OP (Admin), Kick, and Ban controls.',
        '1-click "Switch to Offline Mode & Restart" banner for TLauncher auth errors.',
        'Full console search, Errors/Warn filter, and Download Log button.',
      ],
      onEnter: () => { if (state.selectedId) switchTab('players'); },
    },
    {
      version: '1.5.3',
      badge: '4. Cloud Sync & Friend Invites',
      title: '1-Click Friend Invites & Host Hand-Off',
      description: 'Connect free 10 GB Koofr WebDAV once (with built-in "Create Account" & "Check Cloud Connection" buttons) so friends can host when your laptop is off.',
      bullets: [
        'Generate 1-click Invite Codes (optional PIN lock) — friends paste once, zero manual typing!',
        'See Online Friends & promote anyone to Admin or Co-Host from the live roster.',
        'Eye show/hide toggle on every password, token, and PIN input.',
      ],
      onEnter: () => { if (state.selectedId) switchTab('sync'); },
    },
    {
      version: '1.6.0',
      badge: '5. Power-Cut Safety & Snapshots',
      title: '1-Minute Auto-Save & 1-Click Restore',
      description: 'MineHost automatically flushes your world every 1 minute and keeps rotating crash-recovery snapshots right on disk.',
      bullets: [
        'Settings shows World Folder link, Auto-Saves link, and live Last Saved time.',
        'Choose cloud backup frequency based on your map size for lag-free play.',
        'Live progress bar & "Close Anyway" warning popup when exiting the game.',
      ],
      onEnter: () => { if (state.selectedId) switchTab('settings'); },
    },
    {
      version: '1.6.4',
      badge: '6. Go Online (Play Anywhere)',
      title: '1-Click Red/Green Go Online Button',
      description: 'Let friends join from any Wi-Fi, hotspot, or city with zero router login using the built-in playit.gg tunnel.',
      bullets: [
        'RED "Go Online" button opens a popup with a single Start button.',
        'Turns GREEN when live with a "Copy Joining Details" button right beside it.',
        'Includes exact friend join steps and a red "Go Offline" button at the bottom.',
      ],
      onEnter: () => {},
    },
    {
      version: '1.6.5',
      badge: '7. Smooth Self-Updates & Tours',
      title: 'Always Up to Date',
      description: 'Click your version badge in Settings anytime to download, verify SHA-256, install, and relaunch on the exact same port — with your Desktop icon kept fresh.',
      bullets: [
        'Every future update shows you only what is new.',
        'Replay this tour anytime from Settings → App Tour & What\'s New.',
      ],
      onEnter: () => {},
    },
  ];

  function compareSemver(a, b) {
    const pa = String(a || '0').replace(/^v/i, '').split('.').map((n) => parseInt(n, 10) || 0);
    const pb = String(b || '0').replace(/^v/i, '').split('.').map((n) => parseInt(n, 10) || 0);
    const len = Math.max(pa.length, pb.length);
    for (let i = 0; i < len; i++) {
      const da = pa[i] || 0;
      const db = pb[i] || 0;
      if (da > db) return 1;
      if (da < db) return -1;
    }
    return 0;
  }

  let tourSteps = [];
  let tourIndex = 0;
  let tourReturnTab = 'console';

  function renderTourStep() {
    const step = tourSteps[tourIndex];
    if (!step) return;
    $('tour-step-counter').textContent = `${tourIndex + 1} / ${tourSteps.length}`;
    $('tour-badge').textContent = step.badge;
    $('tour-title').textContent = step.title;
    $('tour-description').textContent = step.description;

    const ul = $('tour-bullets');
    ul.replaceChildren();
    for (const line of step.bullets || []) {
      const li = document.createElement('li');
      li.textContent = line;
      ul.appendChild(li);
    }

    const dots = $('tour-dots');
    dots.replaceChildren();
    for (let i = 0; i < tourSteps.length; i++) {
      const d = document.createElement('span');
      d.className = `tour-dot${i === tourIndex ? ' active' : ''}`;
      dots.appendChild(d);
    }

    $('btn-tour-ok').textContent = tourIndex >= tourSteps.length - 1 ? 'Finish' : 'OK';
    if (typeof step.onEnter === 'function') {
      try { step.onEnter(); } catch (_) {}
    }
  }

  function finishTour() {
    try {
      if (state.appVersion) {
        localStorage.setItem('minehost.seenVersion', state.appVersion);
      }
    } catch (_) {}
    const modal = $('modal-tour');
    if (modal?.open) modal.close();
    if (state.selectedId && tourReturnTab && document.getElementById(`tab-${tourReturnTab}`)) {
      switchTab(tourReturnTab);
    }
  }

  function openTour(steps, kicker) {
    if (!steps || steps.length === 0) return;
    tourSteps = steps;
    tourIndex = 0;
    tourReturnTab = state.activeTab || 'console';
    $('tour-kicker').textContent = kicker;
    renderTourStep();
    const modal = $('modal-tour');
    if (modal && !modal.open) modal.showModal();
  }

  function maybeShowTourOnBoot() {
    const curVer = state.appVersion || '';
    if (!curVer) return;
    let seen = '';
    try { seen = localStorage.getItem('minehost.seenVersion') || ''; } catch (_) {}
    if (!seen) {
      // Fresh install: walk through all features!
      openTour(FULL_FEATURE_TOUR, `Welcome to MineHost v${curVer}`);
    } else if (compareSemver(curVer, seen) > 0) {
      // Updated to a newer version: show only newly added features!
      const newer = FULL_FEATURE_TOUR.filter((s) => compareSemver(s.version, seen) > 0);
      if (newer.length > 0) {
        openTour(newer, `What's New in v${curVer}`);
      } else {
        try { localStorage.setItem('minehost.seenVersion', curVer); } catch (_) {}
      }
    }
  }

  // --- 1-Click Go Online Modal ---
  function buildJoinDetailsText(srv, addr) {
    const name = srv ? srv.name : 'Minecraft Server';
    const ver = srv ? srv.mcVersion : '(match host version)';
    const joinAddr = addr || (srv?.joinLan || srv?.joinLocal || 'localhost:25565');
    return [
      `Join my Minecraft server: ${name}`,
      `Version: ${ver} (must match exact version!)`,
      `Server Address: ${joinAddr}`,
      ``,
      `How to join (in TLauncher / Minecraft):`,
      `1. Select Minecraft version ${ver} and click Enter the game`,
      `2. Click Multiplayer`,
      `3. Click Add Server`,
      `4. Paste Server Address: ${joinAddr}`,
      `5. Click Done -> double-click to Join!`,
    ].join('\n');
  }

  function syncGoOnlineUI(pl) {
    state.playitStatus = pl || {};
    const running = Boolean(pl?.running);
    const addr = pl?.publicAddr || '';
    const srv = getSelectedServer();

    const headerBtn = $('btn-go-online');
    const headerLabel = $('go-online-label');
    const shareBtn = $('btn-share-join');
    if (headerBtn && headerLabel) {
      headerBtn.classList.toggle('online', running);
      headerBtn.classList.toggle('offline', !running);
      headerLabel.textContent = running ? 'Online' : 'Go Online';
    }
    if (shareBtn) {
      shareBtn.classList.toggle('hidden', !running);
    }

    const modal = $('modal-go-online');
    if (!modal) return;
    const statusLine = $('go-online-status-line');
    const offPanel = $('go-online-off-panel');
    const onPanel = $('go-online-on-panel');
    const stopBtn = $('btn-go-online-stop');
    const claimWrap = $('go-online-claim-wrap');
    const startBtn = $('btn-go-online-start');

    $('go-online-port').textContent = String(srv ? srv.port : 25565);
    offPanel.classList.toggle('hidden', running);
    onPanel.classList.toggle('hidden', !running);
    stopBtn.classList.toggle('hidden', !running);

    if (pl?.installing) {
      statusLine.className = 'update-status-line';
      statusLine.textContent = 'Downloading playit.gg tunnel agent (one-time setup)…';
      startBtn.disabled = true;
      startBtn.textContent = 'Setting up…';
    } else if (running) {
      startBtn.disabled = false;
      startBtn.textContent = 'Start — Go Online';
      if (addr) {
        statusLine.className = 'update-status-line available';
        statusLine.textContent = `ONLINE! Friends can join right now at ${addr}`;
        claimWrap.classList.add('hidden');
      } else if (pl?.claimUrl) {
        statusLine.className = 'update-status-line';
        statusLine.textContent = 'Almost done! Click "Open Claim Link" below once to finish setup.';
        claimWrap.classList.remove('hidden');
        $('go-online-claim-link').href = pl.claimUrl;
      } else {
        statusLine.className = 'update-status-line';
        statusLine.textContent = 'Tunnel started — waiting for your public address…';
        claimWrap.classList.add('hidden');
      }
      const displayAddr = addr || (srv?.joinLan || srv?.joinLocal || 'Waiting for address…');
      $('go-online-addr-text').textContent = displayAddr;
      $('go-online-details-text').value = buildJoinDetailsText(srv, addr || '');
    } else {
      startBtn.disabled = false;
      startBtn.textContent = 'Start — Go Online';
      if (pl?.lastError) {
        statusLine.className = 'update-status-line error';
        statusLine.textContent = pl.lastError;
      } else {
        statusLine.className = 'update-status-line';
        statusLine.textContent = 'Server is currently offline for outside friends. Click Start to go online!';
      }
    }
  }

  async function refreshGoOnlineStatus() {
    try {
      const data = await api('/api/internet/status');
      syncGoOnlineUI(data.playit || {});
      return data.playit || {};
    } catch (_) {
      return state.playitStatus || {};
    }
  }

  async function openGoOnlineModal() {
    $('modal-go-online').showModal();
    await refreshGoOnlineStatus();
    if (state.goOnlinePollTimer) clearInterval(state.goOnlinePollTimer);
    state.goOnlinePollTimer = setInterval(() => {
      if ($('modal-go-online').open) {
        refreshGoOnlineStatus();
      } else {
        clearInterval(state.goOnlinePollTimer);
        state.goOnlinePollTimer = null;
      }
    }, 1500);
  }

  async function startGoOnlineOneClick() {
    const startBtn = $('btn-go-online-start');
    startBtn.disabled = true;
    startBtn.textContent = 'Starting…';
    try {
      let pl = await refreshGoOnlineStatus();
      if (!pl.installed) {
        $('go-online-status-line').textContent = 'Installing playit.gg (one-time download)…';
        await api('/api/internet/playit/install', { method: 'POST' });
        for (let i = 0; i < 60; i++) {
          await new Promise((r) => setTimeout(r, 1000));
          pl = await refreshGoOnlineStatus();
          if (pl.installed) break;
          if (pl.lastError) throw new Error(pl.lastError);
        }
      }
      if (!pl.running) {
        await api('/api/internet/playit/start', { method: 'POST' });
        toast('Going online! Your join details will appear right here.', 'success');
      }
      await refreshGoOnlineStatus();
    } catch (err) {
      toast(`Could not go online: ${err.message}`, 'error');
      $('go-online-status-line').className = 'update-status-line error';
      $('go-online-status-line').textContent = err.message;
      startBtn.disabled = false;
      startBtn.textContent = 'Start — Go Online';
    }
  }

  // --- Easy Internet Play (UPnP / playit.gg) ---
  async function openInternetModal() {
    const srv = getSelectedServer();
    const port = srv ? srv.port : 25565;
    $('upnp-port-label').textContent = String(port);
    $('fw-windows-cmd').textContent = `netsh advfirewall firewall add rule name="Minecraft ${port}" dir=in action=allow protocol=TCP localport=${port}`;
    $('fw-linux-cmd').textContent = `sudo ufw allow ${port}/tcp`;
    $('modal-internet').showModal();
    await refreshInternetStatus();
    if (state.internetPollTimer) clearInterval(state.internetPollTimer);
    state.internetPollTimer = setInterval(() => {
      if ($('modal-internet').open) {
        refreshInternetStatus();
      } else {
        clearInterval(state.internetPollTimer);
        state.internetPollTimer = null;
      }
    }, 2000);
  }

  async function refreshInternetStatus() {
    try {
      const data = await api('/api/internet/status');
      const u = data.upnp || {};
      const pl = data.playit || {};

      const uLine = $('upnp-status-line');
      uLine.className = 'update-status-line';
      $('btn-upnp-close').classList.toggle('hidden', !u.mapped);
      if (u.mapped) {
        uLine.classList.add('available');
        uLine.textContent = u.address
          ? `UPnP active: friends can join ${u.address} (Gateway ${u.gateway || ''})`
          : `UPnP port ${u.port} forwarded on ${u.gateway || 'router'}`;
      } else if (u.lastError) {
        uLine.classList.add('error');
        uLine.textContent = u.lastError;
      } else {
        uLine.textContent = 'Not mapped yet. Click "Open Port (UPnP)" to try automatic router forwarding.';
      }

      const pLine = $('playit-status-line');
      pLine.className = 'update-status-line';
      $('btn-playit-install').classList.toggle('hidden', Boolean(pl.installed));
      $('btn-playit-install').disabled = Boolean(pl.installing);
      $('btn-playit-install').textContent = pl.installing ? 'Downloading…' : 'Install playit.gg';
      $('btn-playit-start').classList.toggle('hidden', !pl.installed || Boolean(pl.running));
      $('btn-playit-stop').classList.toggle('hidden', !pl.running);

      if (pl.lastError) {
        pLine.classList.add('error');
        pLine.textContent = pl.lastError;
      } else if (pl.publicAddr) {
        pLine.classList.add('available');
        pLine.textContent = `Tunnel live! Share ${pl.publicAddr} with friends.`;
      } else if (pl.running) {
        pLine.textContent = pl.claimUrl
          ? 'Open the claim link below to finish linking this agent to your playit.gg account.'
          : 'playit.gg agent is running… waiting for tunnel address.';
      } else if (pl.installing) {
        pLine.textContent = 'Downloading official playit-agent binary from GitHub…';
      } else if (pl.installed) {
        pLine.textContent = `Installed at ${pl.binaryPath}. Click "Start Tunnel" to go online.`;
      } else {
        pLine.textContent = 'Not installed yet. Click "Install playit.gg" to download the official agent automatically.';
      }

      $('playit-claim-row').classList.toggle('hidden', !pl.claimUrl);
      if (pl.claimUrl) $('playit-claim-link').href = pl.claimUrl;
      $('playit-addr-row').classList.toggle('hidden', !pl.publicAddr);
      if (pl.publicAddr) $('playit-addr-text').textContent = pl.publicAddr;
      syncGoOnlineUI(pl);
    } catch (_) {}
  }

  // --- App Settings & GitHub Self-Updater ---
  function renderUpdateStatus(st) {
    if (!st) return;
    state.updateStatus = st;
    const isBusy = ['checking', 'downloading', 'verifying', 'installing', 'restarting'].includes(st.state);

    $('update-dot').classList.toggle('hidden', !st.updateAvailable);
    if (st.currentVersion) {
      $('topbar-version-pill').textContent = `v${st.currentVersion}`;
      $('srv-app-version').textContent = `v${st.currentVersion}`;
      $('settings-version-label').textContent = `v${st.currentVersion}`;
    }
    if (st.exePath) {
      $('settings-exe-path').textContent = st.exePath;
    }

    const btn = $('btn-version-action');
    const cta = $('settings-version-cta');
    btn.disabled = isBusy;
    if (st.state === 'available') {
      cta.textContent = `Install v${st.latestVersion} & Relaunch`;
      $('srv-app-version').textContent = `v${st.currentVersion} → v${st.latestVersion}`;
    } else if (st.state === 'downloading') {
      cta.textContent = 'Downloading…';
    } else if (st.state === 'verifying') {
      cta.textContent = 'Verifying SHA-256…';
    } else if (st.state === 'installing' || st.state === 'restarting') {
      cta.textContent = 'Relaunching…';
    } else if (st.state === 'checking') {
      cta.textContent = 'Checking…';
    } else if (st.state === 'up-to-date') {
      cta.textContent = 'Up to date (re-check)';
    } else {
      cta.textContent = 'Check & Update';
    }

    const line = $('update-status-line');
    line.className = 'update-status-line';
    if (st.error) {
      line.classList.add('error');
      line.textContent = st.error;
    } else if (st.updateAvailable) {
      line.classList.add('available');
      line.textContent = st.message || `MineHost v${st.latestVersion} is available! Click the version button to download, install, and relaunch.`;
    } else {
      line.textContent = st.message || 'Click the version button to check GitHub Releases.';
    }

    const showProg = st.state === 'downloading' || st.state === 'verifying' || st.state === 'installing' || st.state === 'restarting';
    $('update-progress-wrap').classList.toggle('hidden', !showProg);
    if (showProg) {
      const bar = $('update-progress-bar');
      if (st.total > 0) {
        const pct = Math.min(100, Math.round((st.downloaded / st.total) * 100));
        bar.classList.remove('indeterminate');
        bar.style.width = `${pct}%`;
        $('update-progress-bytes').textContent = `${formatBytes(st.downloaded)} / ${formatBytes(st.total)} (${pct}%)`;
      } else {
        bar.classList.add('indeterminate');
        $('update-progress-bytes').textContent = st.downloaded > 0 ? formatBytes(st.downloaded) : (st.message || '');
      }
    }
  }

  async function checkForUpdates(silent = false) {
    try {
      const st = await api('/api/update/check', { method: 'POST' });
      renderUpdateStatus(st);
      if (st.updateAvailable && silent) {
        toast(`Update available: MineHost v${st.latestVersion} (open Settings to install)`, 'success');
      } else if (!silent) {
        toast(st.message || (st.updateAvailable ? `Update v${st.latestVersion} available!` : 'Already up to date'), st.updateAvailable ? 'success' : 'info');
      }
      return st;
    } catch (err) {
      renderUpdateStatus({ ...(state.updateStatus || {}), state: 'error', error: err.message });
      if (!silent) toast(`Update check failed: ${err.message}`, 'error');
      return null;
    }
  }

  async function handleVersionClick() {
    let st = state.updateStatus;
    if (!st || !st.updateAvailable) {
      st = await checkForUpdates(false);
      if (!st || !st.updateAvailable) return;
    }
    try {
      const startSt = await api('/api/update/install', { method: 'POST' });
      renderUpdateStatus(startSt);
      toast(`Downloading MineHost v${st.latestVersion}…`, 'info');
      startUpdatePolling();
    } catch (err) {
      toast(err.message, 'error');
    }
  }

  function startUpdatePolling() {
    if (state.updatePollTimer) clearInterval(state.updatePollTimer);
    const startVer = state.updateStatus?.currentVersion || state.appVersion || '';
    const reloadToVersion = (ver) => {
      clearInterval(state.updatePollTimer);
      state.updatePollTimer = null;
      const target = `${window.location.origin}/?updated=${encodeURIComponent(ver || 'latest')}`;
      window.location.replace(target);
    };
    state.updatePollTimer = setInterval(async () => {
      try {
        const st = await api('/api/update/status');
        // Fast relaunch (especially on Linux): detect new version immediately and hard-reload fresh UI!
        if (startVer && st.currentVersion && st.currentVersion !== startVer) {
          reloadToVersion(st.currentVersion);
          return;
        }
        renderUpdateStatus(st);
        if (st.state === 'restarting' || st.state === 'installing') {
          state.relaunching = true;
        }
        if (st.state === 'error' || (st.state === 'up-to-date' && !state.relaunching)) {
          clearInterval(state.updatePollTimer);
          state.updatePollTimer = null;
        }
      } catch (_) {
        // Server exited to replace executable and relaunch — wait smoothly for it to come back on the same port.
        if (state.relaunching || (state.updateStatus && ['installing', 'restarting'].includes(state.updateStatus.state))) {
          state.relaunching = true;
          $('update-status-line').textContent = 'Installing update and restarting MineHost… please wait a few seconds.';
          try {
            const resp = await fetch('/api/info', { cache: 'no-store' });
            if (resp.ok) {
              const info = await resp.json().catch(() => ({}));
              if (!startVer || !info.appVersion || info.appVersion !== startVer) {
                reloadToVersion(info.appVersion || 'latest');
              }
            }
          } catch (_) {}
        }
      }
    }, 600);
  }

  async function openAppSettingsModal() {
    $('modal-app-settings').showModal();
    try {
      const [upd, auto] = await Promise.all([
        api('/api/update/status'),
        api('/api/autolaunch'),
      ]);
      renderUpdateStatus(upd);
      $('chk-settings-login-autostart').checked = Boolean(auto.loginAutostart);
      $('settings-autolaunch-count').textContent = String((auto.rules || []).length);
    } catch (err) {
      toast(err.message, 'error');
    }
  }

  function bindEvents() {
    $('btn-new-server').addEventListener('click', openCreateModal);
    $('btn-go-online').addEventListener('click', openGoOnlineModal);
    $('btn-go-online-start').addEventListener('click', startGoOnlineOneClick);
    $('btn-go-online-stop').addEventListener('click', async () => {
      try {
        await api('/api/internet/playit/stop', { method: 'POST' });
        toast('Server is now offline for outside friends.', 'info');
        await refreshGoOnlineStatus();
      } catch (err) {
        toast(err.message, 'error');
      }
    });
    $('btn-go-online-copy-addr').addEventListener('click', () => {
      const addr = $('go-online-addr-text').textContent.trim();
      if (addr && !addr.startsWith('Waiting')) copyText(addr, 'Server address copied!');
    });
    const copyAllJoinDetails = () => {
      const srv = getSelectedServer();
      const addr = state.playitStatus?.publicAddr || '';
      const txt = buildJoinDetailsText(srv, addr);
      copyText(txt, 'Joining details copied! Paste & send to your friend.');
    };
    $('btn-go-online-copy-details').addEventListener('click', copyAllJoinDetails);
    $('btn-share-join').addEventListener('click', copyAllJoinDetails);
    $('btn-empty-create').addEventListener('click', openCreateModal);
    $('srv-cloud-badge').addEventListener('click', () => {
      switchTab('sync');
      const srv = getSelectedServer();
      if (srv) runServerCloudCheck(srv.id, false);
    });
    const openInviteModal = () => {
      $('invite-preview-box').classList.add('hidden');
      $('modal-invite-join').showModal();
    };
    $('btn-join-invite').addEventListener('click', openInviteModal);
    $('btn-empty-invite').addEventListener('click', openInviteModal);
    $('btn-preview-invite').addEventListener('click', async () => {
      const box = $('invite-preview-box');
      box.className = 'update-status-line';
      box.classList.remove('hidden');
      try {
        const p = await api('/api/invites/preview', {
          method: 'POST',
          body: JSON.stringify({
            code: $('join-invite-code').value.trim(),
            pin: $('join-invite-pin').value,
          }),
        });
        box.classList.add('available');
        box.textContent = `${p.serverName} · ${p.serverType.toUpperCase()} ${p.mcVersion} · Role: ${(p.grantRole || 'cohost').toUpperCase()} · Sync: ${p.provider.toUpperCase()} · From: ${p.ownerHostName}`;
        if (p.friendUsername && !$('join-mc-user').value.trim()) {
          $('join-mc-user').value = p.friendUsername;
        }
      } catch (err) {
        box.classList.add('error');
        box.textContent = err.message;
      }
    });
    $('invite-join-form').addEventListener('submit', async (e) => {
      e.preventDefault();
      $('btn-accept-invite').disabled = true;
      try {
        const res = await api('/api/invites/accept', {
          method: 'POST',
          body: JSON.stringify({
            code: $('join-invite-code').value.trim(),
            pin: $('join-invite-pin').value,
            hostName: $('join-host-name').value.trim(),
            minecraftUsername: $('join-mc-user').value.trim(),
            pullNow: $('join-pull-now').checked,
          }),
        });
        $('modal-invite-join').close();
        $('invite-join-form').reset();
        $('join-pull-now').checked = true;
        state.selectedId = res.server.id;
        try { localStorage.setItem('minehost.selectedId', res.server.id); } catch (_) {}
        toast(`Joined "${res.server.name}" as ${(res.role || 'cohost').toUpperCase()}! Setting up automatically…`, 'success');
        await refreshServers();
        switchTab('sync');
      } catch (err) {
        toast(err.message, 'error');
      } finally {
        $('btn-accept-invite').disabled = false;
      }
    });
    $('btn-install-shortcut').addEventListener('click', installDesktopShortcut);
    $('btn-empty-shortcut').addEventListener('click', installDesktopShortcut);

    $('btn-app-settings').addEventListener('click', openAppSettingsModal);
    $('btn-srv-open-settings').addEventListener('click', openAppSettingsModal);
    $('btn-srv-settings-autolaunch').addEventListener('click', openAutoLaunchModal);
    $('btn-srv-version-update').addEventListener('click', async () => {
      await openAppSettingsModal();
      await handleVersionClick();
    });
    $('btn-version-action').addEventListener('click', handleVersionClick);
    $('btn-settings-open-autolaunch').addEventListener('click', () => {
      $('modal-app-settings').close();
      openAutoLaunchModal();
    });
    $('btn-settings-java').addEventListener('click', () => {
      $('modal-app-settings').close();
      $('modal-java').showModal();
      refreshJavaModal();
    });
    $('btn-replay-tour').addEventListener('click', () => {
      $('modal-app-settings').close();
      openTour(FULL_FEATURE_TOUR, `MineHost v${state.appVersion || ''} Feature Tour`);
    });
    $('btn-tour-skip').addEventListener('click', finishTour);
    $('btn-tour-ok').addEventListener('click', () => {
      if (tourIndex >= tourSteps.length - 1) {
        finishTour();
      } else {
        tourIndex++;
        renderTourStep();
      }
    });
    $('btn-settings-browser-notif').addEventListener('click', async () => {
      if (!('Notification' in window)) {
        toast('Browser notifications not supported in this window', 'warn');
        return;
      }
      const perm = await Notification.requestPermission();
      toast(perm === 'granted' ? 'Browser alerts enabled!' : `Notification permission: ${perm}`, perm === 'granted' ? 'success' : 'warn');
    });
    $('chk-settings-login-autostart').addEventListener('change', async (e) => {
      try {
        await api('/api/autolaunch/login', {
          method: 'PUT',
          body: JSON.stringify({ enabled: e.target.checked }),
        });
        $('chk-login-autostart').checked = e.target.checked;
        toast(e.target.checked ? 'MineHost will start on login' : 'Disabled login autostart', 'success');
      } catch (err) {
        e.target.checked = !e.target.checked;
        toast(err.message, 'error');
      }
    });

    $('btn-auto-launch').addEventListener('click', openAutoLaunchModal);
    $('btn-srv-autolaunch').addEventListener('click', openAutoLaunchModal);
    $('btn-internet-play').addEventListener('click', openInternetModal);
    $('btn-upnp-open').addEventListener('click', async () => {
      const srv = getSelectedServer();
      const port = srv ? srv.port : 25565;
      try {
        await api('/api/internet/upnp/open', {
          method: 'POST',
          body: JSON.stringify({ port, name: srv ? `MineHost - ${srv.name}` : 'MineHost' }),
        });
        toast(`UPnP opened TCP port ${port}!`, 'success');
      } catch (err) {
        toast(err.message, 'error');
      }
      refreshInternetStatus();
    });
    $('btn-upnp-close').addEventListener('click', async () => {
      const srv = getSelectedServer();
      await api('/api/internet/upnp/close', {
        method: 'POST',
        body: JSON.stringify({ port: srv ? srv.port : 25565 }),
      }).catch((e) => toast(e.message, 'error'));
      refreshInternetStatus();
    });
    $('btn-playit-install').addEventListener('click', async () => {
      try {
        await api('/api/internet/playit/install', { method: 'POST' });
        toast('Downloading playit.gg agent…');
      } catch (err) {
        toast(err.message, 'error');
      }
      refreshInternetStatus();
    });
    $('btn-playit-start').addEventListener('click', async () => {
      try {
        await api('/api/internet/playit/start', { method: 'POST' });
        toast('Started playit.gg tunnel!', 'success');
      } catch (err) {
        toast(err.message, 'error');
      }
      refreshInternetStatus();
    });
    $('btn-playit-stop').addEventListener('click', async () => {
      await api('/api/internet/playit/stop', { method: 'POST' }).catch(() => {});
      toast('Stopped playit.gg tunnel');
      refreshInternetStatus();
    });
    $('btn-copy-playit').addEventListener('click', () => {
      copyText($('playit-addr-text').textContent, 'playit.gg address');
    });
    $('btn-notifications').addEventListener('click', openNotificationsModal);

    $('btn-enable-browser-notif').addEventListener('click', async () => {
      if (!('Notification' in window)) {
        toast('Browser notifications not supported in this window', 'warn');
        return;
      }
      const perm = await Notification.requestPermission();
      toast(perm === 'granted' ? 'Browser alerts enabled!' : `Notification permission: ${perm}`, perm === 'granted' ? 'success' : 'warn');
    });

    $('btn-java-manager').addEventListener('click', () => {
      $('modal-java').showModal();
      refreshJavaModal();
    });

    $('modal-java').addEventListener('close', () => {
      if (state.javaPollTimer) {
        clearInterval(state.javaPollTimer);
        state.javaPollTimer = null;
      }
    });

    for (const btn of document.querySelectorAll('[data-close-modal]')) {
      btn.addEventListener('click', () => $(btn.dataset.closeModal).close());
    }

    for (const dlg of document.querySelectorAll('dialog.modal')) {
      dlg.addEventListener('click', (e) => {
        if (e.target === dlg) dlg.close();
      });
    }

    // Auto Launch modal events
    $('auto-tab-app').addEventListener('click', () => setAutoLaunchMode('app'));
    $('auto-tab-address').addEventListener('click', () => setAutoLaunchMode('address'));
    $('auto-app-search').addEventListener('input', renderInstalledApps);
    $('btn-refresh-apps').addEventListener('click', loadInstalledApps);
    $('auto-server-select').addEventListener('change', (e) => {
      const s = state.servers.find((x) => x.id === e.target.value);
      if (s) $('auto-address-input').value = s.joinLocal;
    });

    $('btn-add-autolaunch').addEventListener('click', async () => {
      const serverId = $('auto-server-select').value;
      if (!serverId) {
        toast('Please create a server first', 'error');
        return;
      }
      const payload = {
        serverId,
        mode: state.autoMode,
        notify: $('auto-notify').checked,
      };
      if (state.autoMode === 'app') {
        payload.appName = $('auto-app-name').value.trim();
        payload.processName = $('auto-app-process').value.trim() || payload.appName;
        payload.execPath = $('auto-app-exec').value.trim();
      } else {
        payload.address = $('auto-address-input').value.trim();
        payload.wakeOnPing = $('auto-wake-on-ping').checked;
      }
      try {
        await api('/api/autolaunch', {
          method: 'POST',
          body: JSON.stringify(payload),
        });
        toast('Auto Launch rule saved!', 'success');
        await refreshAutoLaunchRules();
      } catch (err) {
        toast(err.message, 'error');
      }
    });

    $('chk-login-autostart').addEventListener('change', async (e) => {
      try {
        await api('/api/autolaunch/login', {
          method: 'PUT',
          body: JSON.stringify({ enabled: e.target.checked }),
        });
        toast(e.target.checked ? 'MineHost will start on login' : 'Disabled login autostart', 'success');
      } catch (err) {
        e.target.checked = !e.target.checked;
        toast(err.message, 'error');
      }
    });

    // Create Server events
    for (const radio of document.querySelectorAll('input[name="create-type"]')) {
      radio.addEventListener('change', loadCatalogVersions);
    }
    $('create-snapshots').addEventListener('change', loadCatalogVersions);

    $('create-mem-range').addEventListener('input', (e) => {
      $('create-mem-label').textContent = `${e.target.value} MB`;
    });
    $('set-mem-range').addEventListener('input', (e) => {
      $('set-mem-label').textContent = `${e.target.value} MB`;
    });

    for (const btn of document.querySelectorAll('[data-mem-target]')) {
      btn.addEventListener('click', () => {
        const target = btn.dataset.memTarget;
        const val = btn.dataset.mem;
        $(`${target}-mem-range`).value = val;
        $(`${target}-mem-label`).textContent = `${val} MB`;
      });
    }

    $('create-form').addEventListener('submit', async (e) => {
      e.preventDefault();
      const mcVersion = $('create-version').value;
      if (!mcVersion) {
        toast('Please wait for Minecraft versions to load', 'error');
        return;
      }
      const payload = {
        name: $('create-name').value.trim(),
        type: document.querySelector('input[name="create-type"]:checked').value,
        mcVersion,
        port: Number($('create-port').value) || 25565,
        memoryMB: Number($('create-mem-range').value) || 2048,
        motd: $('create-motd').value.trim(),
        onlineMode: document.querySelector('input[name="create-online-mode"]:checked')?.value !== 'false',
        eulaAccepted: $('create-eula').checked,
        localWorldPath: $('create-local-world').value || '',
      };
      $('btn-create-submit').disabled = true;
      try {
        const created = await api('/api/servers', {
          method: 'POST',
          body: JSON.stringify(payload),
        });
        const kEmail = $('create-koofr-email').value.trim();
        const kPass = $('create-koofr-pass').value;
        const kFolder = ($('create-koofr-folder').value.trim() || 'MineHost-SMP').replace(/^\/+|\/+$/g, '');
        if (kEmail && kPass) {
          await api(`/api/servers/${encodeURIComponent(created.id)}/sync`, {
            method: 'PUT',
            body: JSON.stringify({
              provider: 'webdav',
              webdavUrl: `https://app.koofr.net/dav/Koofr/${kFolder.split('/').map((s) => encodeURIComponent(s)).join('/')}`,
              webdavUser: kEmail,
              webdavPass: kPass,
              autoPullOnAppOpen: true,
              autoPushOnAppClose: true,
              includeAddons: true,
            }),
          }).catch((syncErr) => toast(`Server created, but Koofr save failed: ${syncErr.message}`, 'warn'));
        }
        $('modal-create').close();
        $('create-form').reset();
        $('create-koofr-folder').value = 'MineHost-SMP';
        $('create-koofr-url-preview').textContent = 'https://app.koofr.net/dav/Koofr/MineHost-SMP';
        $('create-cloud-status').classList.add('hidden');
        $('create-mem-range').value = '2048';
        $('create-mem-label').textContent = '2048 MB';
        $('create-port').value = '25565';
        $('create-eula').checked = true;
        state.selectedId = created.id;
        try { localStorage.setItem('minehost.selectedId', created.id); } catch (_) {}
        toast(`Creating "${created.name}"…`, 'success');
        await refreshServers();
        switchTab('console');
      } catch (err) {
        toast(err.message, 'error');
      } finally {
        $('btn-create-submit').disabled = false;
      }
    });

    // Server lifecycle controls
    const serverAction = async (action, label) => {
      const srv = getSelectedServer();
      if (!srv) return;
      try {
        await api(`/api/servers/${encodeURIComponent(srv.id)}/${action}`, { method: 'POST' });
        toast(label, 'success');
        refreshServers();
      } catch (err) {
        toast(err.message, 'error');
      }
    };

    $('btn-start').addEventListener('click', () => serverAction('start', 'Starting server…'));
    $('btn-stop').addEventListener('click', () => serverAction('stop', 'Stopping server gracefully…'));
    $('btn-restart').addEventListener('click', () => serverAction('restart', 'Restarting server…'));
    $('btn-kill').addEventListener('click', () => serverAction('kill', 'Sent force kill signal'));
    $('btn-accept-eula').addEventListener('click', () => serverAction('eula', 'Minecraft EULA accepted'));
    $('btn-fix-auth').addEventListener('click', () => serverAction('fix-auth', 'Switching to Offline Mode and restarting…'));
    $('btn-open-folder').addEventListener('click', () => serverAction('open-folder', 'Opened server folder'));

    $('btn-copy-local').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (srv) copyText(srv.joinLocal, 'local address');
    });
    $('btn-copy-lan').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (srv && srv.joinLan) copyText(srv.joinLan, 'LAN address');
    });
    $('btn-check-public-ip').addEventListener('click', async () => {
      const srv = getSelectedServer();
      if (!srv) return;
      if (state.publicIP) {
        copyText(`${state.publicIP}:${srv.port}`, 'public address');
        return;
      }
      try {
        const data = await api('/api/network/public-ip');
        state.publicIP = data.ip;
        renderSelectedServer();
        copyText(`${state.publicIP}:${srv.port}`, 'public address');
      } catch (err) {
        toast(err.message, 'error');
      }
    });

    for (const tab of document.querySelectorAll('.tab')) {
      tab.addEventListener('click', () => switchTab(tab.dataset.tab));
    }

    // Console commands
    $('console-form').addEventListener('submit', async (e) => {
      e.preventDefault();
      const srv = getSelectedServer();
      const cmd = $('console-input').value.trim();
      if (!srv || !cmd) return;
      try {
        await api(`/api/servers/${encodeURIComponent(srv.id)}/command`, {
          method: 'POST',
          body: JSON.stringify({ command: cmd }),
        });
        $('console-input').value = '';
      } catch (err) {
        toast(err.message, 'error');
      }
    });

    for (const chip of document.querySelectorAll('[data-cmd]')) {
      chip.addEventListener('click', async () => {
        const srv = getSelectedServer();
        if (!srv) return;
        try {
          await api(`/api/servers/${encodeURIComponent(srv.id)}/command`, {
            method: 'POST',
            body: JSON.stringify({ command: chip.dataset.cmd }),
          });
        } catch (err) {
          toast(err.message, 'error');
        }
      });
    }

    $('btn-clear-log').addEventListener('click', () => {
      $('console-output').replaceChildren();
    });
    $('console-search').addEventListener('input', applyLogFiltersAll);
    $('chk-errors-only').addEventListener('change', applyLogFiltersAll);
    $('btn-download-log').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (srv) window.location.href = `/api/servers/${encodeURIComponent(srv.id)}/logs/download`;
    });
    $('btn-error-open-console').addEventListener('click', () => switchTab('console'));
    $('btn-dismiss-checklist').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (!srv) return;
      try { localStorage.setItem(`minehost.checklist.dismissed.${srv.id}`, '1'); } catch (_) {}
      $('setup-checklist').classList.add('hidden');
    });
    $('btn-refresh-snapshots').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (srv) loadSnapshotsList(srv.id);
    });
    $('input-server-icon').addEventListener('change', async (e) => {
      const srv = getSelectedServer();
      const file = e.target.files?.[0];
      if (!srv || !file) return;
      const fd = new FormData();
      fd.append('icon', file);
      try {
        const resp = await fetch(`/api/servers/${encodeURIComponent(srv.id)}/icon`, { method: 'POST', body: fd });
        const data = await resp.json().catch(() => ({}));
        if (!resp.ok) throw new Error(data.error || 'Icon upload failed');
        toast('Server icon updated (64×64 PNG)! Restart server to see it in Minecraft.', 'success');
        await refreshServers();
        syncSettingsForm();
      } catch (err) {
        toast(err.message, 'error');
      } finally {
        e.target.value = '';
      }
    });
    $('btn-remove-server-icon').addEventListener('click', async () => {
      const srv = getSelectedServer();
      if (!srv || !confirm('Remove the custom server icon?')) return;
      try {
        await api(`/api/servers/${encodeURIComponent(srv.id)}/icon`, { method: 'DELETE' });
        toast('Server icon removed', 'info');
        await refreshServers();
        syncSettingsForm();
      } catch (err) {
        toast(err.message, 'error');
      }
    });
    const dz = $('sync-dropzone');
    if (dz) {
      dz.addEventListener('dragover', (e) => { e.preventDefault(); dz.classList.add('dragover'); });
      dz.addEventListener('dragleave', () => dz.classList.remove('dragover'));
      dz.addEventListener('drop', async (e) => {
        e.preventDefault();
        dz.classList.remove('dragover');
        const srv = getSelectedServer();
        const file = e.dataTransfer?.files?.[0];
        if (!srv || !file) return;
        if (!file.name.toLowerCase().endsWith('.zip')) {
          toast('Please drop a .minehost-world.zip file', 'error');
          return;
        }
        const fd = new FormData();
        fd.append('bundle', file);
        try {
          const resp = await fetch(`/api/servers/${encodeURIComponent(srv.id)}/sync/import`, { method: 'POST', body: fd });
          const data = await resp.json().catch(() => ({}));
          if (!resp.ok) throw new Error(data.error || 'Import failed');
          toast(`Imported "${file.name}" successfully!`, 'success');
        } catch (err) {
          toast(err.message, 'error');
        }
      });
    }

    // Players & Verification events
    $('verify-online-mode').addEventListener('change', (e) => {
      $('verify-offline-warning').classList.toggle('hidden', e.target.checked);
      if (!e.target.checked) {
        $('verify-secure-profile').checked = false;
      }
    });

    const saveVerification = async (restart) => {
      const srv = getSelectedServer();
      if (!srv) return;
      try {
        await api(`/api/servers/${encodeURIComponent(srv.id)}/verification`, {
          method: 'PUT',
          body: JSON.stringify({
            onlineMode: $('verify-online-mode').checked,
            whitelistEnabled: $('verify-whitelist').checked,
            enforceSecureProfile: $('verify-secure-profile').checked,
            restart,
          }),
        });
        toast(restart ? 'Saved access rules and restarting server…' : 'Saved access rules (restart for Online Mode changes)', 'success');
        await refreshServers();
        await loadPlayers(srv.id);
      } catch (err) {
        toast(err.message, 'error');
      }
    };

    $('btn-save-verification').addEventListener('click', () => saveVerification(false));
    $('btn-save-restart-verification').addEventListener('click', () => saveVerification(true));

    $('btn-refresh-players').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (srv) loadPlayers(srv.id);
    });

    $('form-whitelist-add').addEventListener('submit', async (e) => {
      e.preventDefault();
      const input = $('input-whitelist-name');
      if (await runPlayerAction('whitelist-add', input.value.trim(), '')) {
        input.value = '';
      }
    });
    $('form-op-add').addEventListener('submit', async (e) => {
      e.preventDefault();
      const input = $('input-op-name');
      if (await runPlayerAction('op', input.value.trim(), '')) {
        input.value = '';
      }
    });
    $('form-ban-add').addEventListener('submit', async (e) => {
      e.preventDefault();
      const nameIn = $('input-ban-name');
      const reasonIn = $('input-ban-reason');
      if (await runPlayerAction('ban', nameIn.value.trim(), reasonIn.value.trim())) {
        nameIn.value = '';
        reasonIn.value = '';
      }
    });

    // Cloud Sync events
    $('create-koofr-folder').addEventListener('input', (e) => {
      const f = (e.target.value.trim() || 'MineHost-SMP').replace(/^\/+|\/+$/g, '');
      const enc = f.split('/').map((s) => encodeURIComponent(s)).join('/');
      $('create-koofr-url-preview').textContent = `https://app.koofr.net/dav/Koofr/${enc}`;
    });
    $('btn-sync-koofr-preset').addEventListener('click', () => {
      const srv = getSelectedServer();
      const folder = srv ? `MineHost-${srv.name.replace(/[^A-Za-z0-9_-]+/g, '-')}` : 'MineHost-SMP';
      $('sync-provider').value = 'webdav';
      $('sync-webdav-url').value = `https://app.koofr.net/dav/Koofr/${folder}`;
      toggleSyncProviderFields();
      toast('Filled Koofr WebDAV URL — enter your email and App Password, then click Test Connection.');
    });
    $('btn-create-check-cloud').addEventListener('click', async () => {
      const kEmail = $('create-koofr-email').value.trim();
      const kPass = $('create-koofr-pass').value;
      const kFolder = ($('create-koofr-folder').value.trim() || 'MineHost-SMP').replace(/^\/+|\/+$/g, '');
      setCloudBanner('create-cloud-status', 'create-cloud-dot', 'create-cloud-text', 'checking', 'Checking Koofr cloud connection…');
      try {
        const res = await api('/api/sync/test', {
          method: 'POST',
          body: JSON.stringify({
            provider: 'webdav',
            webdavUrl: `https://app.koofr.net/dav/Koofr/${kFolder.split('/').map((s) => encodeURIComponent(s)).join('/')}`,
            webdavUser: kEmail,
            webdavPass: kPass,
          }),
        });
        setCloudBanner('create-cloud-status', 'create-cloud-dot', 'create-cloud-text', 'connected', `Connected! ${res.message || 'Ready to sync worlds & invite friends.'}`);
        toast('Koofr cloud connected!', 'success');
      } catch (err) {
        setCloudBanner('create-cloud-status', 'create-cloud-dot', 'create-cloud-text', 'disconnected', `Not connected: ${err.message}`);
        toast(`Cloud check failed: ${err.message}`, 'error');
      }
    });
    $('btn-sync-check-top').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (srv) runServerCloudCheck(srv.id, false);
    });
    $('btn-sync-test').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (srv) runServerCloudCheck(srv.id, true);
    });
    $('sync-provider').addEventListener('change', toggleSyncProviderFields);
    $('btn-sync-refresh').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (srv) loadSync(srv.id, true);
    });
    $('btn-sync-heartbeat').addEventListener('click', async () => {
      const srv = getSelectedServer();
      if (!srv) return;
      try {
        await api(`/api/servers/${encodeURIComponent(srv.id)}/sync/heartbeat`, { method: 'POST' });
        loadSync(srv.id, true);
      } catch (err) {
        toast(err.message, 'error');
      }
    });
    $('btn-generate-invite').addEventListener('click', async () => {
      const srv = getSelectedServer();
      if (!srv) return;
      try {
        const res = await api(`/api/servers/${encodeURIComponent(srv.id)}/sync/invite`, {
          method: 'POST',
          body: JSON.stringify({
            role: $('invite-role').value,
            friendUsername: $('invite-mc-user').value.trim(),
            pin: $('invite-pin').value,
          }),
        });
        $('invite-code-output').value = res.code;
        $('invite-output-wrap').classList.remove('hidden');
        copyText(res.code, res.pinProtected ? 'PIN-protected invite copied! Share code + PIN separately.' : 'Friend invite copied! Paste in WhatsApp/Discord.');
      } catch (err) {
        toast(err.message, 'error');
      }
    });
    $('btn-copy-invite').addEventListener('click', () => {
      const code = $('invite-code-output').value;
      if (code) copyText(code, 'Invite code copied!');
    });
    $('sync-form').addEventListener('submit', async (e) => {
      e.preventDefault();
      const srv = getSelectedServer();
      if (!srv) return;
      try {
        await api(`/api/servers/${encodeURIComponent(srv.id)}/sync`, {
          method: 'PUT',
          body: JSON.stringify({
            provider: $('sync-provider').value,
            hostName: $('sync-hostname').value.trim(),
            minecraftUsername: $('sync-mc-user').value.trim(),
            githubRepo: $('sync-gh-repo').value.trim(),
            githubToken: $('sync-gh-token').value.trim(),
            webdavUrl: $('sync-webdav-url').value.trim(),
            webdavUser: $('sync-webdav-user').value.trim(),
            webdavPass: $('sync-webdav-pass').value,
            folderPath: $('sync-folder-path').value.trim(),
            autoPullOnAppOpen: $('sync-auto-pull').checked,
            autoPushOnAppClose: $('sync-auto-push').checked,
            stopOnlyIfEmpty: $('sync-stop-empty').checked,
            includeAddons: $('sync-include-addons').checked,
            cloudBackupIntervalMin: Number($('sync-backup-interval').value) || 0,
          }),
        });
        toast('Cloud sync settings saved!', 'success');
        loadSync(srv.id, true);
      } catch (err) {
        toast(err.message, 'error');
      }
    });
    const triggerSync = async (endpoint, body, msg) => {
      const srv = getSelectedServer();
      if (!srv) return;
      try {
        await api(`/api/servers/${encodeURIComponent(srv.id)}/sync/${endpoint}`, {
          method: 'POST',
          body: body ? JSON.stringify(body) : undefined,
        });
        toast(msg, 'info');
        state.dismissedPushBanner = false;
        pollCloudPushProgress(srv.id);
        setTimeout(() => loadSync(srv.id, true, true), 1200);
      } catch (err) {
        toast(err.message, 'error');
      }
    };
    $('btn-sync-push').addEventListener('click', () => triggerSync('push', null, 'Stopping server, zipping & pushing world…'));
    $('btn-sync-pull').addEventListener('click', () => triggerSync('pull', { force: false, start: false }, 'Pulling latest world from cloud…'));
    $('btn-sync-pull-start').addEventListener('click', () => triggerSync('pull', { force: false, start: true }, 'Pulling latest world and starting server…'));
    $('btn-sync-force-pull').addEventListener('click', () => triggerSync('pull', { force: true, start: false }, 'Force taking over host lock & pulling…'));
    $('btn-sync-export').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (srv) window.location.href = `/api/servers/${encodeURIComponent(srv.id)}/sync/export?addons=${$('sync-include-addons').checked}`;
    });
    $('btn-scan-local-worlds').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (srv) scanLocalWorldsForServer(srv.id);
    });
    $('btn-create-scan-worlds').addEventListener('click', async () => {
      await loadLocalWorldsIntoSelect();
      toast('Scanned laptop for TLauncher / Minecraft worlds!');
    });
    $('input-sync-import').addEventListener('change', async (e) => {
      const srv = getSelectedServer();
      const file = e.target.files?.[0];
      if (!srv || !file) return;
      const fd = new FormData();
      fd.append('bundle', file);
      try {
        const resp = await fetch(`/api/servers/${encodeURIComponent(srv.id)}/sync/import`, { method: 'POST', body: fd });
        const data = await resp.json().catch(() => ({}));
        if (!resp.ok) throw new Error(data.error || 'Import failed');
        toast('World imported! Previous world backed up in .minehost-prev-backup/', 'success');
      } catch (err) {
        toast(err.message, 'error');
      } finally {
        e.target.value = '';
      }
    });

    // Properties save
    $('properties-form').addEventListener('submit', async (e) => {
      e.preventDefault();
      const srv = getSelectedServer();
      if (!srv) return;
      const updates = {};
      for (const input of $('properties-form').querySelectorAll('[data-prop-key]')) {
        const key = input.dataset.propKey;
        updates[key] = input.type === 'checkbox' ? (input.checked ? 'true' : 'false') : input.value;
      }
      try {
        await api(`/api/servers/${encodeURIComponent(srv.id)}/properties`, {
          method: 'PUT',
          body: JSON.stringify({ properties: updates }),
        });
        toast('Saved server.properties', 'success');
        refreshServers();
      } catch (err) {
        toast(err.message, 'error');
      }
    });

    // Settings save
    $('btn-set-open-world').addEventListener('click', async () => {
      const srv = getSelectedServer();
      if (!srv) return;
      await api(`/api/servers/${encodeURIComponent(srv.id)}/open-folder?target=world`, { method: 'POST' }).catch((err) => toast(err.message, 'error'));
    });
    $('btn-set-cloud-open-world').addEventListener('click', async () => {
      const srv = getSelectedServer();
      if (!srv) return;
      await api(`/api/servers/${encodeURIComponent(srv.id)}/open-folder?target=world`, { method: 'POST' }).catch((err) => toast(err.message, 'error'));
    });
    $('btn-global-sync-close-anyway').addEventListener('click', () => {
      state.dismissedPushBanner = true;
      $('global-sync-banner').classList.add('hidden');
    });
    $('btn-cloud-push-close-anyway').addEventListener('click', () => {
      state.dismissedPushBanner = true;
      $('modal-cloud-push').close();
    });
    $('btn-cloud-push-done').addEventListener('click', () => {
      state.dismissedPushBanner = false;
      $('modal-cloud-push').close();
      $('global-sync-banner').classList.add('hidden');
    });
    $('set-cloud-interval').addEventListener('change', async (e) => {
      const srv = getSelectedServer();
      if (!srv) return;
      const mins = Number(e.target.value) || 0;
      try {
        const cur = await api(`/api/servers/${encodeURIComponent(srv.id)}/sync?remote=false`);
        await api(`/api/servers/${encodeURIComponent(srv.id)}/sync`, {
          method: 'PUT',
          body: JSON.stringify({
            provider: cur.provider || 'none',
            hostName: cur.hostName || '',
            minecraftUsername: cur.minecraftUsername || '',
            githubRepo: cur.githubRepo || '',
            webdavUrl: cur.webdavUrl || '',
            webdavUser: cur.webdavUser || '',
            folderPath: cur.folderPath || '',
            autoPullOnAppOpen: cur.autoPullOnAppOpen,
            autoPushOnAppClose: cur.autoPushOnAppClose,
            stopOnlyIfEmpty: cur.stopOnlyIfEmpty,
            includeAddons: cur.includeAddons,
            cloudBackupIntervalMin: mins,
          }),
        });
        if ($('sync-backup-interval')) $('sync-backup-interval').value = String(mins);
        if (!cur.provider || cur.provider === 'none') {
          toast('Frequency saved, but connect Cloud Sync (Koofr / WebDAV / GitHub) first so backups can upload!', 'warn');
        } else {
          toast(mins > 0 ? `Cloud auto-save set to every ${mins} min` : 'Cloud auto-save set to push on close only', 'success');
        }
      } catch (err) {
        toast(`Could not save frequency: ${err.message}`, 'error');
      }
    });
    $('btn-set-cloud-now').addEventListener('click', async () => {
      const srv = getSelectedServer();
      if (!srv) return;
      state.dismissedPushBanner = false;
      try {
        await api(`/api/servers/${encodeURIComponent(srv.id)}/sync/backup-now`, { method: 'POST' });
        toast('Uploading world snapshot to cloud…', 'info');
        pollCloudPushProgress(srv.id);
      } catch (err) {
        toast(err.message, 'error');
      }
    });
    $('btn-set-open-snaps').addEventListener('click', async () => {
      const srv = getSelectedServer();
      if (!srv) return;
      await api(`/api/servers/${encodeURIComponent(srv.id)}/open-folder?target=autosaves`, { method: 'POST' }).catch((err) => toast(err.message, 'error'));
    });
    $('btn-set-snap-now').addEventListener('click', async () => {
      const srv = getSelectedServer();
      if (!srv) return;
      try {
        const res = await api(`/api/servers/${encodeURIComponent(srv.id)}/snapshot`, { method: 'POST' });
        toast(`Saved snapshot ${res.file} (${formatBytes(res.sizeBytes)})!`, 'success');
        await refreshServers();
        syncSettingsForm();
      } catch (err) {
        toast(`Snapshot failed: ${err.message}`, 'error');
      }
    });
    $('btn-apply-aikar').addEventListener('click', () => {
      $('set-jvm-args').value = OPTIMIZED_JVM_FLAGS;
      toast('Applied optimized G1GC JVM flags (click Save Settings)');
    });

    $('settings-form').addEventListener('submit', async (e) => {
      e.preventDefault();
      const srv = getSelectedServer();
      if (!srv) return;
      try {
        await api(`/api/servers/${encodeURIComponent(srv.id)}`, {
          method: 'PUT',
          body: JSON.stringify({
            name: $('set-name').value.trim(),
            port: Number($('set-port').value) || srv.port,
            memoryMB: Number($('set-mem-range').value) || srv.memoryMB,
            extraJvmArgs: $('set-jvm-args').value.trim(),
            autoRestartTime: $('set-auto-restart')?.value || '',
          }),
        });
        toast('Server settings saved', 'success');
        await refreshServers();
      } catch (err) {
        toast(err.message, 'error');
      }
    });

    // Delete flow
    $('btn-delete-server').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (!srv) return;
      $('delete-server-name').textContent = srv.name;
      $('delete-server-size').textContent = formatBytes(srv.dirSizeBytes);
      $('delete-server-path').textContent = srv.dir;
      const isBusy = srv.status === 'running' || srv.status === 'starting' || srv.status === 'stopping';
      $('delete-force-row').classList.toggle('hidden', !isBusy);
      $('chk-delete-force').checked = true;
      $('modal-delete').showModal();
    });

    $('btn-confirm-delete').addEventListener('click', async () => {
      const srv = getSelectedServer();
      if (!srv) return;
      const force = $('chk-delete-force').checked;
      try {
        const res = await api(`/api/servers/${encodeURIComponent(srv.id)}?force=${force}`, { method: 'DELETE' });
        $('modal-delete').close();
        toast(`Deleted "${srv.name}" and freed ${formatBytes(res.freedBytes)}`, 'success');
        state.selectedId = null;
        try { localStorage.removeItem('minehost.selectedId'); } catch (_) {}
        await refreshServers();
      } catch (err) {
        toast(err.message, 'error');
      }
    });
  }

  function initPasswordToggles() {
    const eyeSVG = '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z"/><circle cx="12" cy="12" r="3"/></svg>';
    const eyeOffSVG = '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94"/><path d="M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19"/><line x1="1" y1="1" x2="23" y2="23"/><path d="M14.12 14.12a3 3 0 1 1-4.24-4.24"/></svg>';
    for (const input of document.querySelectorAll('input[type="password"]')) {
      if (input.parentElement?.classList.contains('pw-wrap')) continue;
      const wrap = document.createElement('div');
      wrap.className = 'pw-wrap';
      input.parentNode.insertBefore(wrap, input);
      wrap.appendChild(input);

      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'pw-toggle';
      btn.title = 'Show password';
      btn.setAttribute('aria-label', 'Show password');
      btn.setAttribute('aria-pressed', 'false');
      btn.innerHTML = eyeSVG;
      btn.addEventListener('click', (e) => {
        e.preventDefault();
        e.stopPropagation();
        const show = input.type === 'password';
        input.type = show ? 'text' : 'password';
        btn.innerHTML = show ? eyeOffSVG : eyeSVG;
        btn.title = show ? 'Hide password' : 'Show password';
        btn.setAttribute('aria-label', show ? 'Hide password' : 'Show password');
        btn.setAttribute('aria-pressed', String(show));
        input.focus();
      });
      wrap.appendChild(btn);
    }
  }

  function updateCloudProgressUI(v) {
    if (!v) return;
    // Reflect live 1-second heartbeat connection state without hitting the cloud again from the browser.
    if (state.selectedId && v.provider && v.provider !== 'none' && typeof v.cloudConnected === 'boolean') {
      if (v.cloudConnected) {
        const hbTime = v.lastHeartbeatAt ? new Date(v.lastHeartbeatAt).toLocaleTimeString() : '';
        applyHeaderCloudPill('connected', `Cloud: Connected (${v.provider})`);
        if (!v.busy && $('sync-conn-banner')) {
          setCloudBanner('sync-conn-banner', 'sync-conn-dot', 'sync-conn-text', 'connected', `Cloud connected (${v.provider})${hbTime ? ` · Heartbeat ${hbTime}` : ''}`);
        }
      } else {
        applyHeaderCloudPill('disconnected', 'Cloud: Disconnected');
        if (!v.busy && $('sync-conn-banner')) {
          setCloudBanner('sync-conn-banner', 'sync-conn-dot', 'sync-conn-text', 'disconnected', `Cloud disconnected: ${v.lastHeartbeatErr || 'Check connection'}`);
        }
      }
    }
    const pct = Math.max(0, Math.min(100, v.busy ? (v.progressPct || 0) : (v.lastSyncAt ? 100 : 0)));
    if ($('set-cloud-interval') && document.activeElement !== $('set-cloud-interval')) {
      $('set-cloud-interval').value = String(v.cloudBackupIntervalMin ?? 0);
    }
    if ($('set-cloud-last')) {
      $('set-cloud-last').textContent = v.lastSyncAt
        ? `${new Date(v.lastSyncAt).toLocaleString()} (Rev #${v.localRevision || 0})`
        : 'Not pushed yet';
    }
    if ($('set-cloud-bar')) $('set-cloud-bar').style.width = `${pct}%`;
    if ($('set-cloud-pct')) $('set-cloud-pct').textContent = `${pct}%`;
    if ($('set-cloud-label')) {
      $('set-cloud-label').textContent = v.busy
        ? (v.phase || 'Uploading world to cloud…')
        : (v.lastSyncAt ? 'All changes synced to cloud' : 'Idle — configure Cloud Sync to auto-save');
    }

    const banner = $('global-sync-banner');
    const modal = $('modal-cloud-push');
    if (v.busy) {
      state.cloudPushActive = true;
      banner.classList.remove('hidden', 'done');
      if (state.dismissedPushBanner) banner.classList.add('hidden');
      $('global-sync-title').textContent = 'Do NOT shut down yet — saving & pushing your world to Cloud…';
      $('global-sync-pct').textContent = `${pct}%`;
      $('global-sync-bar').style.width = `${pct}%`;
      $('global-sync-detail').textContent = v.phase || 'Saving world…';

      if (v.pushWarning && !state.dismissedPushBanner && modal && !modal.open) {
        modal.showModal();
      }
      if (modal && modal.open) {
        $('cloud-push-title').textContent = 'Saving & Pushing World to Cloud…';
        $('cloud-push-warning-text').innerHTML = '<strong>Do NOT shut down or close your laptop yet.</strong> Wait until the progress bar reaches 100% so your latest builds are safely uploaded.';
        $('cloud-push-phase').textContent = v.phase || 'Uploading…';
        $('cloud-push-pct').textContent = `${pct}%`;
        $('cloud-push-bar').style.width = `${pct}%`;
        $('btn-cloud-push-close-anyway').classList.remove('hidden');
        $('btn-cloud-push-done').classList.add('hidden');
      }
    } else if (state.cloudPushActive) {
      state.cloudPushActive = false;
      banner.classList.remove('hidden');
      banner.classList.add('done');
      $('global-sync-title').textContent = 'World saved & pushed to Cloud! Safe to close now.';
      $('global-sync-pct').textContent = '100%';
      $('global-sync-bar').style.width = '100%';
      $('global-sync-detail').textContent = v.lastError ? `Finished with error: ${v.lastError}` : 'Completed cleanly.';
      if (modal && modal.open) {
        $('cloud-push-title').textContent = v.lastError ? 'Cloud Push Finished With Error' : 'World Saved & Pushed!';
        $('cloud-push-warning-text').textContent = v.lastError ? v.lastError : 'Your latest world is safely uploaded to the cloud. You can close safely now.';
        $('cloud-push-phase').textContent = v.lastError ? 'Error' : 'Complete';
        $('cloud-push-pct').textContent = '100%';
        $('cloud-push-bar').style.width = '100%';
        $('btn-cloud-push-close-anyway').classList.add('hidden');
        $('btn-cloud-push-done').classList.remove('hidden');
      } else {
        setTimeout(() => banner.classList.add('hidden'), 6000);
      }
    }
  }

  function pollCloudPushProgress(serverId) {
    if (state.pushPollTimer) clearInterval(state.pushPollTimer);
    state.pushPollTimer = setInterval(async () => {
      try {
        const v = await api(`/api/servers/${encodeURIComponent(serverId)}/sync?remote=false`);
        updateCloudProgressUI(v);
        if (!v.busy) {
          clearInterval(state.pushPollTimer);
          state.pushPollTimer = null;
        }
      } catch (_) {}
    }, 350);
  }

  async function init() {
    initPasswordToggles();
    bindEvents();
    window.addEventListener('beforeunload', (e) => {
      if (state.cloudPushActive) {
        e.preventDefault();
        e.returnValue = '';
      }
    });
    const params = new URLSearchParams(window.location.search);
    const updatedTo = params.get('updated');
    await loadInfo();
    if (updatedTo) {
      toast(`MineHost updated to v${updatedTo} and restarted smoothly!`, 'success');
      window.history.replaceState({}, '', window.location.pathname);
    }
    try {
      const savedId = localStorage.getItem('minehost.selectedId');
      if (savedId) state.selectedId = savedId;
    } catch (_) {}
    await refreshServers();
    await refreshGoOnlineStatus();
    api('/api/autolaunch').then((a) => {
      state.hasAutoLaunch = (a.rules || []).length > 0;
      const srv = getSelectedServer();
      if (srv) renderSetupChecklist(srv);
    }).catch(() => {});
    try {
      const savedTab = localStorage.getItem('minehost.activeTab');
      if (savedTab && state.selectedId && document.getElementById(`tab-${savedTab}`)) {
        switchTab(savedTab);
      }
    } catch (_) {}
    await pollNotifications(true);
    setTimeout(maybeShowTourOnBoot, 350);
    let tickCount = 0;
    state.refreshTimer = setInterval(() => {
      if (document.hidden) return;
      tickCount++;
      refreshServers();
      pollNotifications(false);
      if (state.activeTab === 'players' && state.selectedId && tickCount % 3 === 0) {
        loadPlayers(state.selectedId);
      }
      if (tickCount % 2 === 0 && !($('modal-go-online')?.open)) {
        refreshGoOnlineStatus();
      }
    }, 2000);
    // Single lightweight local-only watcher (<1s, zero network) for live 1s heartbeat status & instant push popup!
    state.localPushWatchTimer = setInterval(() => {
      if (document.hidden || !state.selectedId || state.pushPollTimer) return;
      api(`/api/servers/${encodeURIComponent(state.selectedId)}/sync?remote=false`)
        .then((v) => {
          if (v.busy && !state.cloudPushActive) {
            // Reset dismiss flag only when a brand-new push starts so "Close Anyway" stays closed.
            state.dismissedPushBanner = false;
          }
          updateCloudProgressUI(v);
          if (v.busy) {
            pollCloudPushProgress(state.selectedId);
          }
        })
        .catch(() => {});
    }, 1000);
    setTimeout(() => checkForUpdates(true), 2500);
  }

  init();
})();
