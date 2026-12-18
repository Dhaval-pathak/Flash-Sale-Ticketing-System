package logger

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
)

const (
	ansiReset   = "\033[0m"
	ansiBold    = "\033[1m"
	ansiDim     = "\033[2m"
	ansiCyan    = "\033[36m"
	ansiGreen   = "\033[32m"
	ansiYellow  = "\033[33m"
	ansiRed     = "\033[31m"
	ansiMagenta = "\033[35m"
	ansiBlue    = "\033[34m"
)

// New constructs either a colorful ANSI terminal logger ("pretty") or a JSON logger ("json").
func New(format string, out io.Writer) *slog.Logger {
	if out == nil {
		out = os.Stdout
	}
	if strings.EqualFold(strings.TrimSpace(format), "json") {
		return slog.New(slog.NewJSONHandler(out, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}
	return slog.New(&prettyHandler{
		out:   out,
		level: slog.LevelInfo,
		mu:    &sync.Mutex{},
	})
}

type prettyHandler struct {
	out   io.Writer
	level slog.Level
	attrs []slog.Attr
	group string
	mu    *sync.Mutex
}

func (h *prettyHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level
}

func (h *prettyHandler) Handle(_ context.Context, r slog.Record) error {
	ts := r.Time.Format("15:04:05.000")
	lvlBadge := formatLevel(r.Level)

	var b strings.Builder
	b.WriteString(ansiDim)
	b.WriteString(ts)
	b.WriteString(ansiReset)
	b.WriteByte(' ')
	b.WriteString(lvlBadge)
	b.WriteByte(' ')
	b.WriteString(ansiBold)
	b.WriteString(r.Message)
	b.WriteString(ansiReset)

	appendAttr := func(a slog.Attr) {
		if a.Equal(slog.Attr{}) {
			return
		}
		key := a.Key
		if h.group != "" {
			key = h.group + "." + key
		}
		val := fmt.Sprint(a.Value.Any())
		b.WriteByte(' ')
		b.WriteString(ansiDim)
		b.WriteString(key)
		b.WriteString("=")
		b.WriteString(ansiReset)
		b.WriteString(colorizeValue(key, val))
	}

	for _, a := range h.attrs {
		appendAttr(a)
	}
	r.Attrs(func(a slog.Attr) bool {
		appendAttr(a)
		return true
	})
	b.WriteByte('\n')

	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := io.WriteString(h.out, b.String())
	return err
}

func (h *prettyHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	merged := make([]slog.Attr, 0, len(h.attrs)+len(attrs))
	merged = append(merged, h.attrs...)
	merged = append(merged, attrs...)
	return &prettyHandler{
		out:   h.out,
		level: h.level,
		attrs: merged,
		group: h.group,
		mu:    h.mu,
	}
}

func (h *prettyHandler) WithGroup(name string) slog.Handler {
	g := name
	if h.group != "" && name != "" {
		g = h.group + "." + name
	} else if name == "" {
		g = h.group
	}
	return &prettyHandler{
		out:   h.out,
		level: h.level,
		attrs: h.attrs,
		group: g,
		mu:    h.mu,
	}
}

func formatLevel(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return ansiRed + ansiBold + "[ERR ]" + ansiReset
	case l >= slog.LevelWarn:
		return ansiYellow + ansiBold + "[WARN]" + ansiReset
	case l <= slog.LevelDebug:
		return ansiBlue + "[DBG ]" + ansiReset
	default:
		return ansiCyan + ansiBold + "[INFO]" + ansiReset
	}
}

func colorizeValue(key, val string) string {
	switch key {
	case "status":
		switch {
		case strings.HasPrefix(val, "2"):
			return ansiGreen + ansiBold + val + ansiReset
		case val == "409" || val == "410":
			return ansiYellow + ansiBold + val + ansiReset
		case val == "429":
			return ansiMagenta + ansiBold + val + ansiReset
		case strings.HasPrefix(val, "4") || strings.HasPrefix(val, "5"):
			return ansiRed + ansiBold + val + ansiReset
		}
	case "method":
		return ansiBlue + ansiBold + val + ansiReset
	case "error":
		return ansiRed + val + ansiReset
	case "latency_ms", "duration":
		return ansiCyan + val + ansiReset
	}
	return val
}
