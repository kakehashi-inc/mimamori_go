package modules

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// bareLogger returns a logger that writes the messages of every level to w,
// without time and level (as the tests read them).
func bareLogger(w io.Writer) *slog.Logger {
	return NewLogger(w, w, LogOptions{Bare: true})
}

// writeCounter keeps every write it receives.
type writeCounter struct {
	mu     sync.Mutex
	writes []string
}

func (w *writeCounter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes = append(w.writes, string(p))
	return len(p), nil
}

func (w *writeCounter) all() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.writes...)
}

// A log line is "YYYY-MM-DD HH:MM:SS LEVEL message" in local time: Info on
// the standard output's writer, Warn and Error on the standard error's,
// nothing below Info; the message is written as it is, quotes and line
// breaks included, with one line break at its end.
func TestLogHandlerLines(t *testing.T) {
	var out, errOut bytes.Buffer
	l := NewLogger(&out, &errOut, LogOptions{})
	before := time.Now().Truncate(time.Second)
	LogInfof(l, "agent %q started", "a b")
	LogWarnf(l, "sync: cannot reach the central: %v", "refused")
	LogErrorf(l, "worker panic: %v\n%s", "boom", "goroutine 1:\n\tmain.go:1\n")
	l.Debug("not written")
	after := time.Now()

	line := regexp.MustCompile(`^(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}) (INFO|WARN|ERROR) `)
	check := func(got, level, message string) {
		t.Helper()
		m := line.FindStringSubmatch(got)
		if m == nil || m[2] != level || got[len(m[0]):] != message {
			t.Fatalf("line %q, want %s %q", got, level, message)
		}
		at, err := time.ParseInLocation("2006-01-02 15:04:05", m[1], time.Local)
		if err != nil || at.Before(before) || at.After(after) {
			t.Fatalf("time %q is not the local time of the record (%v)", m[1], err)
		}
	}
	check(out.String(), "INFO", "agent \"a b\" started\n")
	warn, errLine, _ := strings.Cut(errOut.String(), "\n")
	check(warn+"\n", "WARN", "sync: cannot reach the central: refused\n")
	check(errLine, "ERROR", "worker panic: boom\ngoroutine 1:\n\tmain.go:1\n")
}

// Each record is one write, also when records of handlers made from the
// same handler are written at the same time.
func TestLogHandlerOneWritePerRecord(t *testing.T) {
	var w writeCounter
	l := NewLogger(&w, &w, LogOptions{Bare: true})
	prefixed := WithMessagePrefix(l, "[builtin-agent] ")
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			LogInfof(l, "plain %d\nsecond line", i)
			LogWarnf(prefixed, "prefixed %d", i)
		}()
	}
	wg.Wait()
	writes := w.all()
	if len(writes) != 40 {
		t.Fatalf("%d writes, want 40", len(writes))
	}
	record := regexp.MustCompile(`^(plain \d+\nsecond line|\[builtin-agent\] prefixed \d+)\n$`)
	for _, s := range writes {
		if !record.MatchString(s) {
			t.Fatalf("write %q is not one whole record", s)
		}
	}
}

// The attributes of a record follow the message as " key=value" (groups
// before the key, separated by dots); empty attributes and empty groups are
// left out.
func TestLogHandlerAttributes(t *testing.T) {
	var out bytes.Buffer
	l := NewLogger(&out, &out, LogOptions{Bare: true})
	l.With("agent", "web-1").WithGroup("run").Info("finished", "state", "success", slog.Group("g", "n", 2), slog.Attr{}, slog.Group("empty"))
	if got, want := out.String(), "finished agent=web-1 run.state=success run.g.n=2\n"; got != want {
		t.Fatalf("line %q, want %q", got, want)
	}
}

// The prefix of WithMessagePrefix comes in front of the message, after the
// time and the level; a nil logger stays nil and the entry points write
// nothing for it.
func TestLogMessagePrefix(t *testing.T) {
	var out bytes.Buffer
	l := WithMessagePrefix(NewLogger(&out, &out, LogOptions{}), "[builtin-agent] ")
	LogInfof(l, "started (agent workers %d)", 2)
	if !regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2} INFO \[builtin-agent\] started \(agent workers 2\)\n$`).MatchString(out.String()) {
		t.Fatalf("line %q", out.String())
	}
	if WithMessagePrefix(nil, "x") != nil {
		t.Fatal("a nil logger got a prefix")
	}
	LogInfof(nil, "nothing")
	LogWarnf(nil, "nothing")
	LogErrorf(nil, "nothing")
}

// The log.Logger of slog.NewLogLogger (the library's own lines) writes each
// line once, at its level.
func TestLogHandlerLogLogger(t *testing.T) {
	var out, errOut bytes.Buffer
	l := NewLogger(&out, &errOut, LogOptions{Bare: true})
	slog.NewLogLogger(l.Handler(), slog.LevelWarn).Printf("http: TLS handshake error from %s: EOF\n", "192.0.2.1:5")
	if out.Len() != 0 || errOut.String() != "http: TLS handshake error from 192.0.2.1:5: EOF\n" {
		t.Fatalf("stdout %q, stderr %q", out.String(), errOut.String())
	}
}

// A record without a time is written with the current time; the level
// names are DEBUG, INFO, WARN and ERROR whatever the level between them.
func TestLogHandlerLevelsAndTime(t *testing.T) {
	var out bytes.Buffer
	h := NewLogHandler(&out, &out, LogOptions{})
	if err := h.Handle(context.Background(), slog.NewRecord(time.Time{}, slog.LevelWarn+2, "m", 0)); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2} WARN m\n$`).MatchString(out.String()) || strings.HasPrefix(out.String(), "0001") {
		t.Fatalf("line %q", out.String())
	}
	for level, want := range map[slog.Level]string{slog.LevelDebug: "DEBUG", slog.LevelInfo: "INFO", slog.LevelInfo + 1: "INFO",
		slog.LevelWarn: "WARN", slog.LevelError: "ERROR", slog.LevelError + 4: "ERROR"} {
		if got := logLevelName(level); got != want {
			t.Errorf("level %v: %s, want %s", level, got, want)
		}
	}
	if h.Enabled(context.Background(), slog.LevelDebug) || !h.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("Info and above are written, Debug is not")
	}
}
