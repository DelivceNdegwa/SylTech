// Package routers is everything Syltech does with MikroTik routers: the tunnel hubs, status, downtime records
// and (next) the RouterOS API work. Same tables and the same rules as the Django app (apps/routers).
package routers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/messages"
)

const (
	Pending    = "pending"
	Connecting = "connecting"
	Online     = "online"
	Offline    = "offline"
	Error      = "error"
)

// Column is a column name spliced into SQL. It's a distinct type so that only constants written in this package
// can become one: a string variable (say, from a request) doesn't compile. Values always go as $n parameters.
type Column string

// Set is one more column SetStatus writes.
type Set struct {
	Col Column
	Val any
}

type Store struct {
	DB      *pgxpool.Pool
	SiteURL string // for links in emails
}

// SetStatus changes a router's status. When it actually changes it logs an event (if there's a message), opens a
// downtime record when an online router stops working, and closes it, with a "back online" notice if the ISP
// was alerted, when it works again. All in one transaction.
func (s Store) SetStatus(ctx context.Context, id, status, message string, set ...Set) (changed bool, err error) {
	extra, args := "", []any{id, status}
	for _, f := range set {
		args = append(args, f.Val)
		extra += fmt.Sprintf(", %s = $%d", f.Col, len(args))
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var old, name, ispID string
		var enabled bool
		var firstOnline *time.Time
		err := tx.QueryRow(ctx, `SELECT status, name, isp_id::text, enabled, first_online_at
			FROM routers_router WHERE id = $1 FOR UPDATE`, id).Scan(&old, &name, &ispID, &enabled, &firstOnline)
		if err != nil {
			return err
		}
		if status == Online {
			_, err = tx.Exec(ctx, `UPDATE routers_router SET status = $2, last_error = '', last_seen_at = now(),
				first_online_at = COALESCE(first_online_at, now()), updated_at = now()`+extra+` WHERE id = $1`, args...)
		} else {
			_, err = tx.Exec(ctx, `UPDATE routers_router SET status = $2, updated_at = now()`+extra+` WHERE id = $1`, args...)
		}
		if err != nil || old == status {
			return err
		}
		changed = true
		// the maps and "internet near you" show status; availability counts outages (opened or closed below)
		if _, err := tx.Exec(ctx, `SELECT pg_notify('syld_forget', 'near'), pg_notify('syld_forget', 'avail')`); err != nil {
			return err
		}
		if message != "" {
			if _, err := tx.Exec(ctx, `INSERT INTO routers_routerevent (router_id, kind, message, created_at)
				VALUES ($1, $2, left($3, 255), now())`, id, status, message); err != nil {
				return err
			}
		}
		switch status {
		case Offline, Error:
			if !enabled || firstOnline == nil {
				return nil // never online yet: that's setup, not downtime
			}
			cause := "offline"
			if status == Error {
				cause = "error"
			}
			// Customers affected: active home customers on it plus hotspot users it last reported.
			_, err := tx.Exec(ctx, `INSERT INTO routers_routerincident
					(isp_id, router_id, started_at, cause, customers, severity, notified, note)
				SELECT r.isp_id, r.id, now(), $2,
					(SELECT count(*) FROM subscribers_subscriber s
						WHERE s.router_id = r.id AND NOT s.is_disabled AND s.expires_at > now())
					+ COALESCE(floor((r.stats -> 'clients' ->> 'hotspot')::numeric)::int, 0),
					'low', '', ''
				FROM routers_router r WHERE r.id = $1
				ON CONFLICT (router_id) WHERE ended_at IS NULL DO NOTHING`, id, cause)
			return err
		case Online:
			var notified string
			var started time.Time
			err := tx.QueryRow(ctx, `UPDATE routers_routerincident SET ended_at = now(), note = ''
				WHERE router_id = $1 AND ended_at IS NULL RETURNING notified, started_at`, id).Scan(&notified, &started)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil || notified == "" {
				return err
			}
			return messages.Notify(ctx, tx, s.SiteURL, messages.Notification{ISP: ispID, Kind: "router_up", Severity: "info",
				Title: name + " is back online", Body: "It was down for " + Human(time.Since(started)) + ".", Link: "/routers/" + id})
		}
		return nil
	})
	return changed, err
}

// Human is how long something lasted, the way the dashboard says it ("7 min", "2 h 5 min", "3 d 4 h").
func Human(d time.Duration) string {
	s := int(d.Seconds())
	switch {
	case s < 3600:
		return fmt.Sprintf("%d min", max(1, s/60))
	case s < 86400:
		return fmt.Sprintf("%d h %d min", s/3600, s%3600/60)
	default:
		return fmt.Sprintf("%d d %d h", s/86400, s%86400/3600)
	}
}
