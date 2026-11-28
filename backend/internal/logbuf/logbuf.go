package logbuf

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

// Ring allocates lazily and returns copies in chronological order.
type Ring[T any] struct {
	mu        sync.Mutex
	data      []T
	next, max int
}

func New[T any](max int) *Ring[T] { return &Ring[T]{max: max} }
func (r *Ring[T]) Add(v T) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.data) < r.max {
		r.data = append(r.data, v)
		return
	}
	r.data[r.next] = v
	r.next = (r.next + 1) % r.max
}
func (r *Ring[T]) Last(n int) []T {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := len(r.data)
	n = min(max(n, 0), l)
	out := make([]T, n)
	for i := range out {
		out[i] = r.data[(r.next+l-n+i)%l]
	}
	return out
}

type Entry struct {
	TS    int64          `json:"ts"`
	Level string         `json:"level"`
	Msg   string         `json:"msg"`
	Attrs map[string]any `json:"attrs"`
}

var secretText = regexp.MustCompile(`(?i)(首次注册密钥[：:]|密码重置码[：:]|\bbearer[ \t]+|\b(?:password|token|jwt_secret|setup_key|reset_code)[ \t]*[=:][ \t]*)[^\r\n]*`)

func Clean(s string, limit int) string {
	s = secretText.ReplaceAllString(s, "${1} ****")
	s = strings.ToValidUTF8(s, "�")
	if len(s) <= limit {
		return s
	}
	i := limit - len("…")
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i] + "…"
}
func sensitive(k string) bool {
	k = strings.ToLower(k)
	for _, word := range []string{"password", "token", "secret", "authorization", "setup", "reset_code", "credential", "cookie"} {
		if strings.Contains(k, word) {
			return true
		}
	}
	return false
}

type Handler struct {
	slog.Handler
	store *Ring[Entry]
	attrs []scoped
	group string
}
type scoped struct {
	prefix string
	attr   slog.Attr
}

func Tee(sink slog.Handler, store *Ring[Entry]) slog.Handler {
	return &Handler{Handler: sink, store: store}
}
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	out := *h
	out.Handler = h.Handler.WithAttrs(attrs)
	out.attrs = append([]scoped(nil), h.attrs...)
	for _, a := range attrs {
		out.attrs = append(out.attrs, scoped{h.group, a})
	}
	return &out
}
func (h *Handler) WithGroup(name string) slog.Handler {
	out := *h
	out.Handler = h.Handler.WithGroup(name)
	if name != "" {
		out.group += name + "."
	}
	return &out
}
func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	attrs := make(map[string]any)
	for _, v := range h.attrs {
		put(attrs, v.prefix, v.attr, 0)
	}
	r.Attrs(func(a slog.Attr) bool { put(attrs, h.group, a, 0); return len(attrs) < 32 })
	h.store.Add(Entry{TS: r.Time.Unix(), Level: strings.ToLower(r.Level.String()), Msg: Clean(r.Message, 2048), Attrs: attrs})
	return h.Handler.Handle(ctx, r)
}
func put(out map[string]any, prefix string, a slog.Attr, depth int) {
	if len(out) >= 32 || depth >= 8 {
		return
	}
	key := prefix + a.Key
	if sensitive(key) {
		out[key] = "****"
		return
	}
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindGroup:
		if a.Key != "" {
			key += "."
		}
		for _, child := range v.Group() {
			put(out, key, child, depth+1)
		}
	case slog.KindInt64:
		out[key] = v.Int64()
	case slog.KindUint64:
		out[key] = v.Uint64()
	case slog.KindBool:
		out[key] = v.Bool()
	case slog.KindString:
		out[key] = Clean(v.String(), 512)
	case slog.KindAny:
		// Do not serialize arbitrary structs that may contain private fields.
		if e, ok := v.Any().(error); ok {
			out[key] = Clean(e.Error(), 512)
		} else {
			out[key] = fmt.Sprintf("<%T>", v.Any())
		}
	default:
		out[key] = Clean(v.String(), 512)
	}
}
