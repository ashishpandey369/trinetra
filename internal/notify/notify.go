package notify

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Event represents a notification event shown inside the dashboard and sent to the OS.
type Event struct {
	ID        int64  `json:"id"`
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"` // info, success, warn, error
	Title     string `json:"title"`
	Message   string `json:"message"`
	ServerID  string `json:"serverId,omitempty"`
}

// Center stores recent notification events for the web UI and dispatches native OS notifications.
type Center struct {
	mu     sync.Mutex
	nextID int64
	events []Event
	max    int
}

// NewCenter creates a notification center keeping up to max recent events.
func NewCenter(max int) *Center {
	if max <= 0 {
		max = 60
	}
	return &Center{
		max:    max,
		events: make([]Event, 0, max),
	}
}

// Emit records an event and dispatches a best-effort native OS desktop notification.
func (c *Center) Emit(level, title, message, serverID string) Event {
	ev := Event{
		Timestamp: time.Now().Format(time.RFC3339),
		Level:     level,
		Title:     title,
		Message:   message,
		ServerID:  serverID,
	}
	c.mu.Lock()
	c.nextID++
	ev.ID = c.nextID
	if len(c.events) >= c.max {
		copy(c.events, c.events[1:])
		c.events[len(c.events)-1] = ev
	} else {
		c.events = append(c.events, ev)
	}
	c.mu.Unlock()

	go SendDesktop(title, message, level)
	return ev
}

// Since returns events with ID > afterID in chronological order.
func (c *Center) Since(afterID int64) []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Event, 0)
	for _, ev := range c.events {
		if ev.ID > afterID {
			out = append(out, ev)
		}
	}
	return out
}

// Latest returns the most recent events (newest first).
func (c *Center) Latest(limit int) []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	if limit <= 0 || limit > len(c.events) {
		limit = len(c.events)
	}
	out := make([]Event, 0, limit)
	for i := len(c.events) - 1; i >= len(c.events)-limit; i-- {
		out = append(out, c.events[i])
	}
	return out
}

// SendDesktop delivers a best-effort native desktop notification without failing if headless.
func SendDesktop(title, message, level string) {
	title = cleanText(title, 80)
	message = cleanText(message, 220)
	if title == "" {
		title = "MineHost"
	}

	switch runtime.GOOS {
	case "windows":
		sendWindows(title, message)
	case "darwin":
		sendDarwin(title, message)
	default:
		sendLinux(title, message, level)
	}
}

func sendLinux(title, message, level string) {
	bin, err := exec.LookPath("notify-send")
	if err != nil {
		return
	}
	urgency := "normal"
	if level == "error" {
		urgency = "critical"
	}
	cmd := exec.Command(bin, "-a", "MineHost", "-u", urgency, title, message)
	_ = cmd.Run()
}

func sendDarwin(title, message string) {
	bin, err := exec.LookPath("osascript")
	if err != nil {
		return
	}
	script := fmt.Sprintf(`display notification %q with title %q`, message, title)
	_ = exec.Command(bin, "-e", script).Run()
}

func sendWindows(title, message string) {
	// Single-quoted PowerShell literals avoid script injection when single quotes are doubled.
	psTitle := strings.ReplaceAll(title, "'", "''")
	psMsg := strings.ReplaceAll(message, "'", "''")
	script := fmt.Sprintf(`
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
$xml = New-Object Windows.Data.Xml.Dom.XmlDocument
$template = '<toast><visual><binding template="ToastGeneric"><text>%s</text><text>%s</text></binding></visual></toast>'
$xml.LoadXml($template)
$toast = [Windows.UI.Notifications.ToastNotification]::new($xml)
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('MineHost').Show($toast)
`, escapeXML(psTitle), escapeXML(psMsg))
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	_ = cmd.Run()
}

func cleanText(s string, maxLen int) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	if len(s) > maxLen {
		s = s[:maxLen-1] + "…"
	}
	return s
}

func escapeXML(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
	)
	return r.Replace(s)
}
