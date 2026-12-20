package api

// Cached public answers are dropped the moment what they show changes. Whoever changes it (Django while it still
// owns a screen, or syld) sends pg_notify('syld_forget', what) in the same transaction, so the message arrives
// exactly when the change is committed: never before (a stale re-read), never lost to a crash in between.
// One connection listens; when it drops, everything cached is forgotten (a message may have been missed).

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/payments"
)

const forgetChannel = "syld_forget"

// Forget drops a cached answer: "portal:<slug>" (an ISP's hotspot page), "near" (any router's pin, reach or an
// ISP's payments: the map answers), "directory" (who is listed), "mode" (payment test mode), "avail" (an outage opened or closed).
func Forget(what string) {
	switch {
	case strings.HasPrefix(what, "portal:"):
		portalPages.del(strings.TrimPrefix(what, "portal:"))
	case what == "near":
		nearVersion.Add(1)
	case what == "avail": // an outage opened or closed: availability numbers are recomputed
		availVersion.Add(1)
	case what == "directory":
		directory.del("d")
		nearVersion.Add(1)
	case what == "site": // Platform → Site content saved: FAQs, guides, legal pages
		sitePages.clear()
	case what == "mode":
		payments.ForgetMode()
		nearVersion.Add(1)
	}
}

func forgetAll() {
	portalPages.clear()
	sitePages.clear()
	availVersion.Add(1)
	directory.del("d")
	nearVersion.Add(1)
	payments.ForgetMode()
}

// Listen follows the forget messages until ctx ends.
func Listen(ctx context.Context, db *pgxpool.Pool) {
	for ctx.Err() == nil {
		if err := listenOnce(ctx, db); err != nil && ctx.Err() == nil {
			slog.Warn("cache listener reconnecting", "err", err)
		}
		forgetAll()
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

func listenOnce(ctx context.Context, db *pgxpool.Pool) error {
	conn, err := db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "LISTEN "+forgetChannel); err != nil {
		return err
	}
	defer func() { // don't hand a listening connection back to the pool
		_, _ = conn.Exec(context.Background(), "UNLISTEN *")
	}()
	forgetAll() // anything changed while not listening
	for {
		n, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		Forget(n.Payload)
	}
}
