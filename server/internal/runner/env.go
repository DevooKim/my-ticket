package runner

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"my-ticket/server/internal/ade"
)

type envKey struct{}

// withEnv carries the runner's [env] to the git and shell commands of the
// finish steps, which are plain functions shared by every run.
func withEnv(ctx context.Context, env ade.Env) context.Context {
	if len(env) == 0 {
		return ctx
	}
	return context.WithValue(ctx, envKey{}, env)
}

// environ is the environment a command started under ctx gets.
func environ(ctx context.Context) []string {
	env, _ := ctx.Value(envKey{}).(ade.Env)
	return env.Environ(os.Environ())
}

// redact keeps [env] values out of what goes to the server: a tool's error
// or output may name the folders it was given.
func (r *Runner) redact(msg *Message) {
	if len(r.Env) == 0 {
		return
	}
	msg.Error = r.Env.Redact(msg.Error)
	msg.Body = r.Env.Redact(msg.Body)
	for i := range msg.Models {
		msg.Models[i].Error = r.Env.Redact(msg.Models[i].Error)
	}
}

// redactHandler does the same for the runner's log.
type redactHandler struct {
	slog.Handler
	env ade.Env
}

func (h redactHandler) Handle(ctx context.Context, rec slog.Record) error {
	out := slog.NewRecord(rec.Time, rec.Level, h.env.Redact(rec.Message), rec.PC)
	rec.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.attr(a))
		return true
	})
	return h.Handler.Handle(ctx, out)
}

func (h redactHandler) attr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, h.env.Redact(v.String()))
	case slog.KindAny:
		return slog.String(a.Key, h.env.Redact(fmt.Sprint(v.Any())))
	case slog.KindGroup:
		group := v.Group()
		attrs := make([]any, len(group))
		for i, g := range group {
			attrs[i] = h.attr(g)
		}
		return slog.Group(a.Key, attrs...)
	}
	return a
}

func (h redactHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	out := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		out[i] = h.attr(a)
	}
	return redactHandler{h.Handler.WithAttrs(out), h.env}
}

func (h redactHandler) WithGroup(name string) slog.Handler {
	return redactHandler{h.Handler.WithGroup(name), h.env}
}
