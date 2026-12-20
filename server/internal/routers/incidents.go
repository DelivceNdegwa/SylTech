package routers

// Outage alerts (apps/routers/incidents.py): an open outage gets more urgent the longer it lasts and the more
// customers it carries, and the ISP is told each time it goes up a level. Blips under 3 minutes are recorded but
// never alerted on, so a flaky link doesn't flood anyone.

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/messages"
)

const notifyAfter = 3 * time.Minute

var levels = map[string]int{"": -1, "low": 0, "high": 1, "critical": 2}

// Severity: longer, and more customers affected, is worse.
func Severity(down time.Duration, customers int) string {
	switch {
	case down >= time.Hour || (down >= 15*time.Minute && customers >= 20):
		return "critical"
	case down >= 15*time.Minute || customers >= 20:
		return "high"
	}
	return "low"
}

// customersOn: active home customers on the router plus the hotspot users it last reported.
const customersOn = `(SELECT count(*) FROM subscribers_subscriber s WHERE s.router_id = r.id AND NOT s.is_disabled AND s.expires_at > now())
	+ COALESCE(floor((r.stats -> 'clients' ->> 'hotspot')::numeric)::int, 0)`

// Escalate runs every minute: it opens records for routers that are down without one (down before records
// began, or a missed change), then raises open outages and alerts the ISP when one goes up a level.
func (s Store) Escalate(ctx context.Context) error {
	tag, err := s.DB.Exec(ctx, `INSERT INTO routers_routerincident (isp_id, router_id, started_at, cause, customers, severity, notified, note)
		SELECT r.isp_id, r.id, LEAST(COALESCE(r.last_seen_at, now()), now()), CASE WHEN r.status = 'error' THEN 'error' ELSE 'offline' END,
			`+customersOn+`, 'low', '', ''
		FROM routers_router r WHERE r.enabled AND r.status IN ('offline', 'error') AND r.first_online_at IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM routers_routerincident i WHERE i.router_id = r.id AND i.ended_at IS NULL)
		LIMIT 500 ON CONFLICT (router_id) WHERE ended_at IS NULL DO NOTHING`)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 { // availability numbers change
		if _, err := s.DB.Exec(ctx, `SELECT pg_notify('syld_forget', 'avail')`); err != nil {
			return err
		}
	}
	type open struct {
		id                      int64
		isp, router, name, site string
		severity, notified      string
		customers               int
		started                 time.Time
	}
	rows, err := s.DB.Query(ctx, `SELECT i.id, i.isp_id::text, r.id::text, r.name, COALESCE(r.site, ''), i.severity, i.notified, i.customers, i.started_at
		FROM routers_routerincident i JOIN routers_router r ON r.id = i.router_id WHERE i.ended_at IS NULL LIMIT 5000`)
	if err != nil {
		return err
	}
	var all []open
	for rows.Next() {
		var o open
		if err := rows.Scan(&o.id, &o.isp, &o.router, &o.name, &o.site, &o.severity, &o.notified, &o.customers, &o.started); err != nil {
			rows.Close()
			return err
		}
		all = append(all, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	now := time.Now()
	for _, o := range all {
		down := now.Sub(o.started)
		level := Severity(down, o.customers)
		severity := o.severity
		if levels[level] > levels[o.severity] {
			severity = level
		}
		due := down >= notifyAfter && levels[level] > levels[o.notified]
		notified := o.notified
		if due {
			notified = level
		}
		if severity == o.severity && notified == o.notified {
			continue
		}
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			// conditional: two runs can't both send the same alert
			tag, err := tx.Exec(ctx, `UPDATE routers_routerincident SET severity = $3, notified = $4
				WHERE id = $1 AND notified = $2 AND ended_at IS NULL`, o.id, o.notified, severity, notified)
			if err != nil || tag.RowsAffected() == 0 || !due {
				return err
			}
			who := ""
			if o.customers > 0 {
				who = fmt.Sprintf(" %d customers affected.", o.customers)
			}
			title := o.name + " is down"
			if o.notified != "" {
				title = fmt.Sprintf("%s still down (%s)", o.name, Human(down))
			}
			where := ""
			if o.site != "" {
				where = o.site + ": "
			}
			if err := messages.Notify(ctx, tx, s.SiteURL, messages.Notification{ISP: o.isp, Kind: "router_down", Severity: level,
				Link: "/routers/" + o.router, Title: title, Body: where + "not answering for " + Human(down) + "." + who}); err != nil {
				return err
			}
			if level != "critical" {
				return nil
			}
			named := o.name
			if o.site != "" {
				named += " (" + o.site + ")"
			}
			return messages.AlertISP(ctx, tx, o.isp, "Syltech: "+named+" has been down "+Human(down)+"."+who, fmt.Sprintf("inc:%d", o.id))
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// PruneIncidents drops outage records older than ~13 months (daily; enough for a year-on-year view).
func (s Store) PruneIncidents(ctx context.Context) error {
	for {
		tag, err := s.DB.Exec(ctx, `DELETE FROM routers_routerincident WHERE id IN (SELECT id FROM routers_routerincident
			WHERE ended_at < now() - interval '400 days' LIMIT 5000)`)
		if err != nil || tag.RowsAffected() < 5000 {
			return err
		}
	}
}
