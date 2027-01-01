package server

import (
	"sync"
	"time"
)

// LogEntry represents a single line emitted by a Minecraft server or MineHost lifecycle event.
type LogEntry struct {
	Seq       int64  `json:"seq"`
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"` // INFO, WARN, ERROR, SYSTEM, CMD
	Line      string `json:"line"`
}

// ConsoleBuffer stores recent log lines in a bounded ring buffer and fans out live lines to subscribers.
type ConsoleBuffer struct {
	mu          sync.Mutex
	maxLines    int
	nextSeq     int64
	entries     []LogEntry
	subscribers map[chan LogEntry]struct{}
}

// NewConsoleBuffer creates a ConsoleBuffer keeping up to maxLines recent entries.
func NewConsoleBuffer(maxLines int) *ConsoleBuffer {
	if maxLines <= 0 {
		maxLines = 1500
	}
	return &ConsoleBuffer{
		maxLines:    maxLines,
		entries:     make([]LogEntry, 0, maxLines),
		subscribers: make(map[chan LogEntry]struct{}),
	}
}

// Append adds a line and broadcasts it to active subscribers without blocking.
func (c *ConsoleBuffer) Append(level, line string) LogEntry {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.nextSeq++
	entry := LogEntry{
		Seq:       c.nextSeq,
		Timestamp: time.Now().Format("15:04:05"),
		Level:     level,
		Line:      line,
	}
	if len(c.entries) >= c.maxLines {
		copy(c.entries, c.entries[1:])
		c.entries[len(c.entries)-1] = entry
	} else {
		c.entries = append(c.entries, entry)
	}
	for ch := range c.subscribers {
		select {
		case ch <- entry:
		default:
			// Drop oldest subscriber event if browser tab is severely stalled.
		}
	}
	return entry
}

// Snapshot returns a copy of buffered log entries.
func (c *ConsoleBuffer) Snapshot() []LogEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]LogEntry, len(c.entries))
	copy(out, c.entries)
	return out
}

// Subscribe returns a snapshot of current entries plus a live channel for subsequent lines.
func (c *ConsoleBuffer) Subscribe() ([]LogEntry, chan LogEntry, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()

	snap := make([]LogEntry, len(c.entries))
	copy(snap, c.entries)

	ch := make(chan LogEntry, 128)
	c.subscribers[ch] = struct{}{}
	unsub := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if _, ok := c.subscribers[ch]; ok {
			delete(c.subscribers, ch)
			close(ch)
		}
	}
	return snap, ch, unsub
}

// DetectLogLevel classifies common Minecraft server log line levels.
func DetectLogLevel(line string) string {
	switch {
	case containsAny(line, "/ERROR]", "[ERROR]", "Exception", "ERROR:", "FATAL"):
		return "ERROR"
	case containsAny(line, "/WARN]", "[WARN]", "WARNING", "WARN:"):
		return "WARN"
	default:
		return "INFO"
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if len(sub) <= len(s) && indexString(s, sub) >= 0 {
			return true
		}
	}
	return false
}

func indexString(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
