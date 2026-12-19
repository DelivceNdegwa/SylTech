package routers

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"syltech/internal/base"
)

// Runner starts the router jobs Django asks for (POST /run {"task": <Celery task name>, "args": [...]}): the same
// names, so each call site in Django changes by one line. It answers at once and does the job in the background,
// as Celery's .delay did.
type Runner struct {
	Routers *Routers
	Ctx     context.Context // syld's: jobs stop with it
	Others  map[string]Job  // jobs from other parts of syld, by task name
}

// Job turns a task's arguments into the work to do (or an error for bad arguments).
type Job func(args []json.RawMessage) (func(context.Context) error, error)

func (h Runner) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Task string            `json:"task"`
		Args []json.RawMessage `json:"args"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	job, err := h.job(req.Task, req.Args)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(h.Ctx, 3*time.Minute)
		defer cancel()
		if err := base.Safe(req.Task, func() error { return job(ctx) }); err != nil && ctx.Err() == nil {
			slog.Warn("router job failed", "task", req.Task, "err", err)
		}
	}()
	w.WriteHeader(http.StatusAccepted)
}

func (h Runner) job(task string, args []json.RawMessage) (func(context.Context) error, error) {
	rs := h.Routers
	var s1, s2, s3 string
	var n int64
	var on bool
	parse := func(into ...any) error {
		if len(args) < len(into) {
			return fmt.Errorf("%s: %d arguments, want %d", task, len(args), len(into))
		}
		for i, v := range into {
			if err := json.Unmarshal(args[i], v); err != nil {
				return fmt.Errorf("%s: argument %d: %w", task, i, err)
			}
		}
		return nil
	}
	switch task {
	case "apps.routers.verify_router":
		if err := parse(&s1); err != nil {
			return nil, err
		}
		return func(ctx context.Context) error { _, err := rs.Verify(ctx, s1); return err }, nil
	case "apps.routers.apply_wifi":
		if len(args) == 1 {
			args = append(args, json.RawMessage("false"))
		}
		if err := parse(&s1, &on); err != nil {
			return nil, err
		}
		return func(ctx context.Context) error { return rs.SetWifi(ctx, s1, on) }, nil
	case "apps.routers.disconnect_session":
		if err := parse(&s1, &s2, &s3); err != nil {
			return nil, err
		}
		return func(ctx context.Context) error { return rs.Disconnect(ctx, s1, s2, s3) }, nil
	case "apps.routers.speedtest_watch":
		if err := parse(&n); err != nil {
			return nil, err
		}
		return func(ctx context.Context) error { return rs.WatchSpeedTest(ctx, n) }, nil
	case "apps.routers.speedtest_login":
		if err := parse(&n, &s1); err != nil {
			return nil, err
		}
		return func(ctx context.Context) error { return rs.AddTestLogin(ctx, n, s1) }, nil
	}
	if j, ok := h.Others[task]; ok {
		return j(args)
	}
	return nil, fmt.Errorf("unknown task %q", task)
}
