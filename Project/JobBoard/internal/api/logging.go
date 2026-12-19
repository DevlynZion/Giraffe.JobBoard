package api

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
)

const redacted = "[REDACTED]"

var tokenPattern = regexp.MustCompile(`jbt_[A-Za-z0-9_\-]+`)

func NewLogger(w io.Writer, team bool) *slog.Logger {
	var next slog.Handler
	if team {
		next = slog.NewJSONHandler(w, nil)
	} else {
		next = slog.NewTextHandler(w, nil)
	}
	return slog.New(NewRedactingHandler(next))
}

type redactingHandler struct {
	next slog.Handler
}

func NewRedactingHandler(next slog.Handler) slog.Handler {
	return &redactingHandler{next: next}
}

func (h *redactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *redactingHandler) Handle(ctx context.Context, rec slog.Record) error {
	out := slog.NewRecord(rec.Time, rec.Level, redactString(rec.Message), rec.PC)
	rec.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(redactAttr(a))
		return true
	})
	return h.next.Handle(ctx, out)
}

func (h *redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		clean[i] = redactAttr(a)
	}
	return &redactingHandler{next: h.next.WithAttrs(clean)}
}

func (h *redactingHandler) WithGroup(name string) slog.Handler {
	return &redactingHandler{next: h.next.WithGroup(name)}
}

func sensitiveKey(key string) bool {
	k := strings.ToLower(key)
	return strings.Contains(k, "authorization") || strings.Contains(k, "cookie")
}

func redactString(s string) string {
	if !strings.Contains(s, "jbt_") {
		return s
	}
	return tokenPattern.ReplaceAllString(s, "jbt_"+redacted)
}

func redactAttr(a slog.Attr) slog.Attr {
	a.Value = a.Value.Resolve()
	if sensitiveKey(a.Key) {
		return slog.String(a.Key, redacted)
	}
	switch a.Value.Kind() {
	case slog.KindString:
		return slog.String(a.Key, redactString(a.Value.String()))
	case slog.KindGroup:
		group := a.Value.Group()
		clean := make([]slog.Attr, len(group))
		for i, g := range group {
			clean[i] = redactAttr(g)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(clean...)}
	case slog.KindAny:
		return slog.Attr{Key: a.Key, Value: redactAny(a.Value)}
	}
	return a
}

func redactAny(v slog.Value) slog.Value {
	switch x := v.Any().(type) {
	case http.Header:
		return slog.AnyValue(redactHeader(x))
	case []string:
		clean := make([]string, len(x))
		for i, s := range x {
			clean[i] = redactString(s)
		}
		return slog.AnyValue(clean)
	}
	text := fmt.Sprint(v.Any())
	if clean := redactString(text); clean != text {
		return slog.StringValue(clean)
	}
	return v
}

func redactHeader(h http.Header) http.Header {
	clean := make(http.Header, len(h))
	for name, values := range h {
		if sensitiveKey(name) {
			clean[name] = []string{redacted}
			continue
		}
		vs := make([]string, len(values))
		for i, s := range values {
			vs[i] = redactString(s)
		}
		clean[name] = vs
	}
	return clean
}

type loggerKey struct{}

func withLogger(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey{}, l)
}

func loggerFrom(r *http.Request) *slog.Logger {
	if l, ok := r.Context().Value(loggerKey{}).(*slog.Logger); ok {
		return l
	}
	return slog.New(NewRedactingHandler(slog.Default().Handler()))
}
