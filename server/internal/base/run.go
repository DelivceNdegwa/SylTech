package base

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"
)

// Safe runs fn and turns a panic into a logged error, so one bad job never stops the program.
func Safe(name string, fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
			slog.Error("job panicked", "job", name, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	return fn()
}

// Every runs fn now and then every d until ctx ends. Runs never overlap: a slow run delays the next one.
func Every(ctx context.Context, name string, d time.Duration, fn func(context.Context) error) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		start := time.Now()
		if err := Safe(name, func() error { return fn(ctx) }); err != nil && ctx.Err() == nil {
			slog.Warn("job failed", "job", name, "err", err, "took", time.Since(start))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
