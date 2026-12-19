package subscribers

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestExpiredCustomersAreCutOffOnceAndTheirRoutersResync(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close) // registered first, so it runs after the test's own cleanups
	var router, sub, fresh string
	if err := db.QueryRow(ctx, `SELECT s.router_id::text FROM subscribers_subscriber s JOIN routers_router r ON r.id = s.router_id WHERE r.connection = 'demo' LIMIT 1`).Scan(&router); err != nil {
		t.Fatal(err)
	}
	add := func(ends string) (id string) {
		if err := db.QueryRow(ctx, `INSERT INTO subscribers_subscriber SELECT (jsonb_populate_record(NULL::subscribers_subscriber, to_jsonb(s) ||
			jsonb_build_object('id', gen_random_uuid(), 'username', 'go-exp-' || substr(md5(random()::text), 1, 8), 'mac_address', '',
				'kind', 'pppoe', 'router_id', $1::uuid, 'expires_at', `+ends+`, 'expired_handled_at', NULL, 'phone', '', 'email', ''))).*
			FROM (SELECT * FROM subscribers_subscriber s WHERE s.router_id = $1::uuid LIMIT 1) s RETURNING id::text`, router).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = db.Exec(ctx, `DELETE FROM subscribers_subscriber WHERE id = $1`, id) })
		return id
	}
	sub, fresh = add("now() - interval '1 minute'"), add("now() + interval '1 day'")
	_, _ = db.Exec(ctx, `UPDATE routers_router SET packages_changed_at = now() - interval '1 hour' WHERE id = $1`, router)
	if err := (&Expiry{DB: db}).Run(ctx); err != nil {
		t.Fatal(err)
	}
	var handled, untouched, resync bool
	_ = db.QueryRow(ctx, `SELECT (SELECT expired_handled_at IS NOT NULL FROM subscribers_subscriber WHERE id = $1),
		(SELECT expired_handled_at IS NULL FROM subscribers_subscriber WHERE id = $2),
		(SELECT packages_changed_at > now() - interval '1 minute' FROM routers_router WHERE id = $3)`, sub, fresh, router).Scan(&handled, &untouched, &resync)
	if !handled || !untouched || !resync {
		t.Fatal(handled, untouched, resync)
	}
}
