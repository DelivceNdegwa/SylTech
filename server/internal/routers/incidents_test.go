package routers

import (
	"context"
	"testing"
	"time"
)

func TestSeverity(t *testing.T) {
	for _, c := range []struct {
		down time.Duration
		n    int
		want string
	}{{5 * time.Minute, 3, "low"}, {5 * time.Minute, 20, "high"}, {16 * time.Minute, 3, "high"}, {16 * time.Minute, 20, "critical"}, {61 * time.Minute, 0, "critical"}} {
		if got := Severity(c.down, c.n); got != c.want {
			t.Errorf("%v %d: %s", c.down, c.n, got)
		}
	}
}

func TestOutagesEscalateAndAlertOncePerLevel(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	s := Store{DB: db, SiteURL: "https://syl.example"}
	down, _ := newRouter(t, db, Offline, true)
	unrecorded, _ := newRouter(t, db, Offline, true) // down with no record (e.g. before records began)
	if _, err := db.Exec(ctx, `INSERT INTO routers_routerincident (isp_id, router_id, started_at, cause, customers, severity, notified, note)
		SELECT isp_id, id, now() - interval '20 minutes', 'offline', 25, 'low', '', '' FROM routers_router WHERE id = $1`, down); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // the alerts it queued (to demo ISPs)
		_, _ = db.Exec(ctx, `DELETE FROM sms_message WHERE dedupe IN (SELECT 'inc:' || id FROM routers_routerincident WHERE router_id = ANY($1::uuid[]))`,
			[]string{down, unrecorded})
		_, _ = db.Exec(ctx, `DELETE FROM mail_email WHERE dedupe IN (SELECT 'notif:' || id FROM notifications_notification
			WHERE link = ANY($1::text[]))`, []string{"/routers/" + down, "/routers/" + unrecorded})
	})
	for range 2 {
		if err := s.Escalate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var severity, notified, title string
	var alerts, opened int
	_ = db.QueryRow(ctx, `SELECT severity, notified FROM routers_routerincident WHERE router_id = $1 AND ended_at IS NULL`, down).Scan(&severity, &notified)
	_ = db.QueryRow(ctx, `SELECT count(*), min(title) FROM notifications_notification WHERE link = '/routers/' || $1 AND kind = 'router_down'
		AND severity = 'critical'`, down).Scan(&alerts, &title)
	_ = db.QueryRow(ctx, `SELECT count(*) FROM routers_routerincident WHERE router_id = $1 AND ended_at IS NULL`, unrecorded).Scan(&opened)
	if severity != "critical" || notified != "critical" || alerts != 1 || title == "" || opened != 1 {
		t.Fatal(severity, notified, alerts, title, opened)
	}
}
