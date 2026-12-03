package modules

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"
)

// logTimeLayout is the layout of the time at the start of a log line (local
// time).
const logTimeLayout = "2006-01-02 15:04:05"

// LogOptions are the options of a LogHandler.
type LogOptions struct {
	// Bare leaves out the time and the level: a line is the message with
	// its attributes only.
	Bare bool
}

// LogHandler is the slog.Handler of the program's logs. It writes a record
// as the line "YYYY-MM-DD HH:MM:SS LEVEL message key=value ..." (local time;
// LEVEL is DEBUG, INFO, WARN or ERROR) in one write: a record below Warn to
// out, Warn and above to errOut. The message and the values are written as
// they are, line breaks included, and a line break ends the record unless it
// ends with one already. Records below Info are not written. A handler and
// the handlers made from it (WithAttrs, WithGroup) write one record at a
// time.
type LogHandler struct {
	mu     *sync.Mutex
	out    io.Writer
	errOut io.Writer
	opts   LogOptions
	// attrs are the attributes given to WithAttrs as written; group is the
	// prefix of the keys of the attributes that follow ("a.b.").
	attrs []byte
	group string
}

// NewLogHandler returns a LogHandler that writes the records below Warn to
// out and the others to errOut.
func NewLogHandler(out, errOut io.Writer, opts LogOptions) *LogHandler {
	return &LogHandler{mu: &sync.Mutex{}, out: out, errOut: errOut, opts: opts}
}

// NewLogger returns a logger that writes with a new LogHandler.
func NewLogger(out, errOut io.Writer, opts LogOptions) *slog.Logger {
	return slog.New(NewLogHandler(out, errOut, opts))
}

// Enabled reports whether a record of level is written: Info and above.
func (h *LogHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelInfo
}

// Handle writes the record r. A record without a time gets the current
// time.
func (h *LogHandler) Handle(_ context.Context, r slog.Record) error {
	var b []byte
	if !h.opts.Bare {
		t := r.Time
		if t.IsZero() {
			t = time.Now()
		}
		b = t.Local().AppendFormat(b, logTimeLayout)
		b = append(b, ' ')
		b = append(b, logLevelName(r.Level)...)
		b = append(b, ' ')
	}
	b = append(b, r.Message...)
	b = append(b, h.attrs...)
	r.Attrs(func(a slog.Attr) bool {
		b = appendLogAttr(b, h.group, a)
		return true
	})
	if len(b) == 0 || b[len(b)-1] != '\n' {
		b = append(b, '\n')
	}
	w := h.out
	if r.Level >= slog.LevelWarn {
		w = h.errOut
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := w.Write(b)
	return err
}

// WithAttrs returns a handler that writes attrs after the message of every
// record, before the record's own attributes.
func (h *LogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	h2 := *h
	h2.attrs = slices.Clip(h.attrs)
	for _, a := range attrs {
		h2.attrs = appendLogAttr(h2.attrs, h.group, a)
	}
	return &h2
}

// WithGroup returns a handler that writes the keys of the attributes that
// follow after the group's name and a dot.
func (h *LogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	h2 := *h
	h2.group = h.group + name + "."
	return &h2
}

// logLevelName returns the name of level in a log line: DEBUG below Info,
// INFO below Warn, WARN below Error and ERROR from Error on.
func logLevelName(level slog.Level) string {
	switch {
	case level < slog.LevelInfo:
		return "DEBUG"
	case level < slog.LevelWarn:
		return "INFO"
	case level < slog.LevelError:
		return "WARN"
	}
	return "ERROR"
}

// appendLogAttr appends the attribute a as " key=value" to b, its key after
// prefix (the names of its groups). A group appends its attributes with its
// name added to the prefix (a group without a name adds nothing to it). An
// empty attribute and a group without attributes append nothing.
func appendLogAttr(b []byte, prefix string, a slog.Attr) []byte {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return b
	}
	if a.Value.Kind() == slog.KindGroup {
		if a.Key != "" {
			prefix += a.Key + "."
		}
		for _, g := range a.Value.Group() {
			b = appendLogAttr(b, prefix, g)
		}
		return b
	}
	b = append(b, ' ')
	b = append(b, prefix...)
	b = append(b, a.Key...)
	b = append(b, '=')
	return append(b, a.Value.String()...)
}

// prefixHandler writes the records with its handler, with prefix in front of
// the message.
type prefixHandler struct {
	slog.Handler
	prefix string
}

func (h prefixHandler) Handle(ctx context.Context, r slog.Record) error {
	r.Message = h.prefix + r.Message
	return h.Handler.Handle(ctx, r)
}

func (h prefixHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return prefixHandler{h.Handler.WithAttrs(attrs), h.prefix}
}

func (h prefixHandler) WithGroup(name string) slog.Handler {
	return prefixHandler{h.Handler.WithGroup(name), h.prefix}
}

// WithMessagePrefix returns a logger that writes with the handler of l, with
// prefix in front of every message. For a nil l it returns nil.
func WithMessagePrefix(l *slog.Logger, prefix string) *slog.Logger {
	if l == nil {
		return nil
	}
	return slog.New(prefixHandler{l.Handler(), prefix})
}

// LogInfof writes to l, at the level Info, the message that fmt.Sprintf
// makes of format and a. A nil l writes nothing.
func LogInfof(l *slog.Logger, format string, a ...any) {
	logf(l, slog.LevelInfo, format, a...)
}

// LogWarnf is LogInfof at the level Warn.
func LogWarnf(l *slog.Logger, format string, a ...any) {
	logf(l, slog.LevelWarn, format, a...)
}

// LogErrorf is LogInfof at the level Error.
func LogErrorf(l *slog.Logger, format string, a ...any) {
	logf(l, slog.LevelError, format, a...)
}

// logf writes to l, at level, the message that fmt.Sprintf makes of format
// and a, when l is not nil and writes that level.
func logf(l *slog.Logger, level slog.Level, format string, a ...any) {
	ctx := context.Background()
	if l == nil || !l.Enabled(ctx, level) {
		return
	}
	l.Log(ctx, level, fmt.Sprintf(format, a...))
}
