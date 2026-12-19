// Package subscribers is the ISPs' customers (apps/subscribers).
package subscribers

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/messages"
)

// Expiry switches off customers whose time ran out (every few seconds). The partial index on rows not yet
// handled keeps it cheap however many customers there are. Their routers are marked changed, so the package
// sync cuts them off within seconds; home customers are told their package ended.
type Expiry struct {
	DB   *pgxpool.Pool
	Text *messages.Texter
}

func (e *Expiry) Run(ctx context.Context) error {
	for {
		var homes []string
		var n int
		err := pgx.BeginFunc(ctx, e.DB, func(tx pgx.Tx) error {
			now := time.Now()
			rows, err := tx.Query(ctx, `SELECT id::text, isp_id::text, router_id::text, kind FROM subscribers_subscriber
				WHERE expires_at <= $1 AND expired_handled_at IS NULL ORDER BY expires_at LIMIT 2000 FOR UPDATE SKIP LOCKED`, now)
			if err != nil {
				return err
			}
			var ids, direct, hotspotISPs []string
			for rows.Next() {
				var id, isp, kind string
				var router *string
				if err := rows.Scan(&id, &isp, &router, &kind); err != nil {
					rows.Close()
					return err
				}
				ids = append(ids, id)
				switch {
				case router != nil:
					direct = append(direct, *router)
				case kind == "hotspot":
					hotspotISPs = append(hotspotISPs, isp) // hotspot users without a router: every hotspot router of the ISP
				}
				if kind == "pppoe" {
					homes = append(homes, id)
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil || len(ids) == 0 {
				return err
			}
			n = len(ids)
			if _, err := tx.Exec(ctx, `UPDATE subscribers_subscriber SET expired_handled_at = $2 WHERE id = ANY($1::uuid[])`, ids, now); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE routers_router SET packages_changed_at = $3
				WHERE id = ANY($1::uuid[]) OR (isp_id = ANY($2::uuid[]) AND mode IN ('hotspot', 'both'))`, direct, hotspotISPs, now)
			return err
		})
		if err != nil {
			return err
		}
		if len(homes) > 0 && e.Text != nil {
			if err := e.Text.Expired(ctx, homes); err != nil {
				return err
			}
		}
		if n < 2000 {
			return nil
		}
	}
}
