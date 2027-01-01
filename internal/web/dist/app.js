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
    setTimeout(() => {
      el.remove();
    }, 3400);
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
      $('data-dir-label').textContent = state.info.dataDir;
      $('data-dir-label').title = state.info.dataDir;
    } catch (err) {
      $('host-meta').textContent = 'Offline';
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
    } catch (err) {
      // Quietly retry on next poll tick.
    }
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

      const sub = document.createElement('div');
      sub.className = 'server-item-sub';
      const typeSpan = document.createElement('span');
      typeSpan.textContent = `${srv.type} ${srv.mcVersion}`;
      const portSpan = document.createElement('span');
      portSpan.textContent = `:${srv.port}`;
      sub.append(typeSpan, portSpan);

      btn.append(top, sub);
      list.appendChild(btn);
    }
  }

  function selectServer(id) {
    if (state.selectedId === id) return;
    state.selectedId = id;
    renderSidebar();
    renderSelectedServer();
    if (state.activeTab === 'properties') {
      loadProperties(id);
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

    $('srv-build-badge').textContent = srv.buildLabel || `${srv.type} ${srv.mcVersion}`;
    $('srv-java-badge').textContent = `Java ${srv.javaMajor || '?'}`;
    $('srv-mem-badge').textContent = `${srv.memoryMB} MB RAM`;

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

    const isBusy = srv.status === 'running' || srv.status === 'starting' || srv.status === 'stopping';
    const isInstalling = srv.status === 'installing';
    $('btn-start').classList.toggle('hidden', isBusy || isInstalling);
    $('btn-start').disabled = !srv.eulaAccepted || !srv.hasServerJar;
    $('btn-stop').classList.toggle('hidden', srv.status !== 'running' && srv.status !== 'starting');
    $('btn-restart').classList.toggle('hidden', srv.status !== 'running');
    $('btn-kill').classList.toggle('hidden', !isBusy);

    // Install / Java-download progress banner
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
    $('banner-error').classList.toggle('hidden', !srv.errorMessage);
    if (srv.errorMessage) {
      $('error-text').textContent = srv.errorMessage;
    }

    // Console input enabled state
    const canSend = srv.status === 'running' || srv.status === 'starting';
    $('console-input').disabled = !canSend;
    $('btn-send-cmd').disabled = !canSend;

    // Delete button disabled when running or installing
    $('btn-delete-server').disabled = isBusy || isInstalling;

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
        const entry = JSON.parse(ev.data);
        appendLogEntry(entry);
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
    for (const btn of document.querySelectorAll('.tab')) {
      const active = btn.dataset.tab === tabName;
      btn.classList.toggle('active', active);
      btn.setAttribute('aria-selected', String(active));
    }
    for (const panel of document.querySelectorAll('.tab-panel')) {
      panel.classList.toggle('active', panel.id === `tab-${tabName}`);
    }
    const srv = getSelectedServer();
    if (!srv) return;
    if (tabName === 'properties') {
      loadProperties(srv.id);
    } else if (tabName === 'settings') {
      syncSettingsForm();
    }
  }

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
    $('set-dir').textContent = srv.dir;
    $('set-java-path').textContent = srv.javaPath || `Auto (Java ${srv.javaMajor})`;
  }

  // Catalog versions loader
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

  // Java Manager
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
    setTimeout(() => $('create-name').focus(), 40);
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

  function bindEvents() {
    $('btn-new-server').addEventListener('click', openCreateModal);
    $('btn-empty-create').addEventListener('click', openCreateModal);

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
      btn.addEventListener('click', () => {
        $(btn.dataset.closeModal).close();
      });
    }

    // Light dismiss for dialogs when clicking backdrop.
    for (const dlg of document.querySelectorAll('dialog.modal')) {
      dlg.addEventListener('click', (e) => {
        if (e.target === dlg) dlg.close();
      });
    }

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
        eulaAccepted: $('create-eula').checked,
      };
      $('btn-create-submit').disabled = true;
      try {
        const created = await api('/api/servers', {
          method: 'POST',
          body: JSON.stringify(payload),
        });
        $('modal-create').close();
        $('create-form').reset();
        $('create-mem-range').value = '2048';
        $('create-mem-label').textContent = '2048 MB';
        $('create-port').value = '25565';
        $('create-eula').checked = true;
        state.selectedId = created.id;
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
    $('btn-open-folder').addEventListener('click', () => serverAction('open-folder', 'Opened server folder'));

    $('btn-copy-local').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (srv) copyText(srv.joinLocal, 'local address');
    });
    $('btn-copy-lan').addEventListener('click', () => {
      const srv = getSelectedServer();
      if (srv && srv.joinLan) copyText(srv.joinLan, 'LAN address');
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
      $('modal-delete').showModal();
    });

    $('btn-confirm-delete').addEventListener('click', async () => {
      const srv = getSelectedServer();
      if (!srv) return;
      try {
        await api(`/api/servers/${encodeURIComponent(srv.id)}`, { method: 'DELETE' });
        $('modal-delete').close();
        toast(`Deleted "${srv.name}"`, 'success');
        state.selectedId = null;
        await refreshServers();
      } catch (err) {
        toast(err.message, 'error');
      }
    });
  }

  async function init() {
    bindEvents();
    await loadInfo();
    await refreshServers();
    state.refreshTimer = setInterval(refreshServers, 1500);
  }

  init();
})();
