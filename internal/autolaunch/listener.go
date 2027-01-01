package autolaunch

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// WakeCallback is called when a Minecraft client connects to a watched address.
type WakeCallback func(ruleID, serverID, remoteAddr string, isLogin bool)

// addressListener binds a TCP address while a Minecraft server is stopped and wakes it on connect.
type addressListener struct {
	ruleID     string
	serverID   string
	serverName string
	listenAddr string
	wakeOnPing bool
	onWake     WakeCallback

	mu      sync.Mutex
	ln      net.Listener
	stopped bool
	lastErr string
}

func newAddressListener(ruleID, serverID, serverName, listenAddr string, wakeOnPing bool, onWake WakeCallback) *addressListener {
	return &addressListener{
		ruleID:     ruleID,
		serverID:   serverID,
		serverName: serverName,
		listenAddr: listenAddr,
		wakeOnPing: wakeOnPing,
		onWake:     onWake,
	}
}

func (l *addressListener) start() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ln != nil {
		return nil
	}
	l.stopped = false
	ln, err := net.Listen("tcp", l.listenAddr)
	if err != nil {
		l.lastErr = err.Error()
		return err
	}
	l.ln = ln
	l.lastErr = ""
	go l.acceptLoop(ln)
	return nil
}

func (l *addressListener) stop() {
	l.mu.Lock()
	l.stopped = true
	ln := l.ln
	l.ln = nil
	l.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
}

func (l *addressListener) isListening() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ln != nil
}

func (l *addressListener) acceptLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			l.mu.Lock()
			if l.ln == ln {
				l.ln = nil
			}
			l.mu.Unlock()
			return
		}
		go l.handleConn(conn)
	}
}

func (l *addressListener) handleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(4 * time.Second))

	nextState, protoVer, err := readHandshake(conn)
	if err != nil {
		// Non-standard TCP probe: still ignore unless wakeOnPing is set.
		if l.wakeOnPing {
			l.stop()
			if l.onWake != nil {
				l.onWake(l.ruleID, l.serverID, conn.RemoteAddr().String(), false)
			}
		}
		return
	}

	switch nextState {
	case 1: // Status ping (multiplayer server list refresh)
		_ = sendStatusResponse(conn, protoVer, fmt.Sprintf("§aMineHost§r · §e%s§r is sleeping — §bjoin to auto-start!", l.serverName))
		if l.wakeOnPing {
			l.stop()
			if l.onWake != nil {
				l.onWake(l.ruleID, l.serverID, conn.RemoteAddr().String(), false)
			}
		}
	case 2: // Login start (player clicked Join!)
		_ = sendLoginDisconnect(conn, fmt.Sprintf("§aMineHost§r is starting §e%s§r!\n§7You'll get a notification when it's ready.\n§7Please reconnect in ~20 seconds.", l.serverName))
		l.stop()
		if l.onWake != nil {
			l.onWake(l.ruleID, l.serverID, conn.RemoteAddr().String(), true)
		}
	}
}

// NormalizeListenAddress converts user inputs like "localhost", "localhost:25565",
// "192.168.1.5:25570", or ":25565" into a bindable TCP listen address and display string.
func NormalizeListenAddress(raw string, defaultPort int) (bindAddr string, displayAddr string, port int, err error) {
	s := strings.TrimSpace(raw)
	if defaultPort <= 0 {
		defaultPort = 25565
	}
	if s == "" {
		s = fmt.Sprintf("localhost:%d", defaultPort)
	}
	// Strip optional protocol prefix if pasted.
	s = strings.TrimPrefix(s, "minecraft://")
	s = strings.TrimPrefix(s, "mc://")
	s = strings.TrimSuffix(s, "/")

	host := ""
	port = defaultPort

	if strings.HasPrefix(s, ":") {
		p, pErr := strconv.Atoi(strings.TrimPrefix(s, ":"))
		if pErr != nil || p < 1024 || p > 65535 {
			return "", "", 0, fmt.Errorf("port must be between 1024 and 65535")
		}
		port = p
		host = ""
	} else if h, pStr, splitErr := net.SplitHostPort(s); splitErr == nil {
		host = strings.TrimSpace(h)
		p, pErr := strconv.Atoi(pStr)
		if pErr != nil || p < 1024 || p > 65535 {
			return "", "", 0, fmt.Errorf("port must be between 1024 and 65535")
		}
		port = p
	} else {
		host = s
	}

	if host == "" || strings.EqualFold(host, "localhost") || host == "0.0.0.0" {
		bindAddr = fmt.Sprintf(":%d", port)
		if host == "" {
			displayAddr = fmt.Sprintf("localhost:%d", port)
		} else {
			displayAddr = fmt.Sprintf("%s:%d", host, port)
		}
		return bindAddr, displayAddr, port, nil
	}

	// If user passed an IP, verify whether it is a valid IPv4/IPv6 or hostname.
	if ip := net.ParseIP(host); ip != nil {
		bindAddr = net.JoinHostPort(ip.String(), strconv.Itoa(port))
		displayAddr = bindAddr
		return bindAddr, displayAddr, port, nil
	}
	// Custom domain / LAN hostname: bind all interfaces on the requested port.
	bindAddr = fmt.Sprintf(":%d", port)
	displayAddr = fmt.Sprintf("%s:%d", host, port)
	return bindAddr, displayAddr, port, nil
}

// --- Minimal Minecraft Java Edition handshake & status packet helpers ---

func readVarInt(r io.ByteReader) (int, error) {
	var numRead int
	var result int
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		val := int(b & 0x7F)
		result |= val << (7 * numRead)
		numRead++
		if numRead > 5 {
			return 0, fmt.Errorf("VarInt too big")
		}
		if (b & 0x80) == 0 {
			break
		}
	}
	return result, nil
}

func writeVarInt(buf *bytes.Buffer, v int) {
	u := uint32(v)
	for {
		if (u & ^uint32(0x7F)) == 0 {
			buf.WriteByte(byte(u))
			return
		}
		buf.WriteByte(byte((u & 0x7F) | 0x80))
		u >>= 7
	}
}

func readString(r *bytes.Reader) (string, error) {
	length, err := readVarInt(r)
	if err != nil || length < 0 || length > 1024 {
		return "", fmt.Errorf("invalid string length")
	}
	b := make([]byte, length)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	return string(b), nil
}

func writeString(buf *bytes.Buffer, s string) {
	writeVarInt(buf, len(s))
	buf.WriteString(s)
}

func readHandshake(r io.Reader) (nextState int, protoVer int, err error) {
	br := &byteReaderWrap{r: r}
	packetLen, err := readVarInt(br)
	if err != nil || packetLen <= 0 || packetLen > 4096 {
		return 0, 0, fmt.Errorf("invalid handshake length")
	}
	payload := make([]byte, packetLen)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, 0, err
	}
	pr := bytes.NewReader(payload)
	packetID, err := readVarInt(pr)
	if err != nil || packetID != 0 {
		return 0, 0, fmt.Errorf("not a handshake packet")
	}
	protoVer, err = readVarInt(pr)
	if err != nil {
		return 0, 0, err
	}
	if _, err = readString(pr); err != nil {
		return 0, 0, err
	}
	var port uint16
	if err = binary.Read(pr, binary.BigEndian, &port); err != nil {
		return 0, 0, err
	}
	nextState, err = readVarInt(pr)
	if err != nil {
		return 0, 0, err
	}
	return nextState, protoVer, nil
}

func writePacket(w io.Writer, packetID int, body []byte) error {
	var idBuf bytes.Buffer
	writeVarInt(&idBuf, packetID)
	var out bytes.Buffer
	writeVarInt(&out, idBuf.Len()+len(body))
	out.Write(idBuf.Bytes())
	out.Write(body)
	_, err := w.Write(out.Bytes())
	return err
}

func sendStatusResponse(conn net.Conn, protoVer int, motd string) error {
	// Consume status request packet (0x00).
	br := &byteReaderWrap{r: conn}
	if reqLen, err := readVarInt(br); err == nil && reqLen > 0 && reqLen < 64 {
		_, _ = io.CopyN(io.Discard, conn, int64(reqLen))
	}

	payload := map[string]any{
		"version": map[string]any{
			"name":     "MineHost Sleeping",
			"protocol": protoVer,
		},
		"players": map[string]any{
			"max":    1,
			"online": 0,
		},
		"description": map[string]string{
			"text": motd,
		},
	}
	rawJSON, _ := json.Marshal(payload)
	var body bytes.Buffer
	writeString(&body, string(rawJSON))
	if err := writePacket(conn, 0x00, body.Bytes()); err != nil {
		return err
	}

	// Echo optional ping packet so Minecraft shows latency instead of "No Connection".
	if pingLen, err := readVarInt(br); err == nil && pingLen > 0 && pingLen <= 32 {
		pingBuf := make([]byte, pingLen)
		if _, err := io.ReadFull(conn, pingBuf); err == nil && len(pingBuf) > 1 && pingBuf[0] == 0x01 {
			_ = writePacket(conn, 0x01, pingBuf[1:])
		}
	}
	return nil
}

func sendLoginDisconnect(conn net.Conn, message string) error {
	reason, _ := json.Marshal(map[string]string{"text": message})
	var body bytes.Buffer
	writeString(&body, string(reason))
	return writePacket(conn, 0x00, body.Bytes())
}

type byteReaderWrap struct {
	r io.Reader
	b [1]byte
}

func (b *byteReaderWrap) ReadByte() (byte, error) {
	_, err := io.ReadFull(b.r, b.b[:])
	return b.b[0], err
}
