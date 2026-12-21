package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/watch"
)

// Platform → Health against a database with syld's schema (TEST_DATABASE_URL): who may see it, and what it shows.
func TestPlatformHealth(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var ok bool
	if db.QueryRow(ctx, `SELECT to_regclass('syld_metrics') IS NOT NULL`).Scan(&ok); !ok {
		t.Skip("database without syld's schema")
	}

	clean := func() {
		_, _ = db.Exec(ctx, `DELETE FROM accounts_user WHERE email LIKE 'health-test-%@example.test'`)
		_, _ = db.Exec(ctx, `DELETE FROM syld_crashes WHERE place = 'health-test'`)
	}
	clean() // what an interrupted run left
	t.Cleanup(clean)
	users := map[string]string{} // role -> id
	for _, role := range []string{"tech", "support"} {
		var id string
		if err := db.QueryRow(ctx, `INSERT INTO accounts_user (id, password, is_superuser, email, full_name, phone, is_active,
				is_staff, is_platform_admin, date_joined, token_version, tour, platform_role)
			VALUES (gen_random_uuid(), '!', false, 'health-test-' || $1 || '@example.test', 'Health test', '', true, false, true,
				now(), 0, '{}', $1) RETURNING id::text`, role).Scan(&id); err != nil {
			t.Fatal(err)
		}
		users[role] = id
	}
	_, _ = db.Exec(ctx, `INSERT INTO syld_metrics (at, cpu, mem_used, mem_total, disk_used, disk_total, syld_mem, goroutines,
		db_conns, requests, errors, slow) VALUES (date_trunc('minute', now()) - interval '3 minutes', 12.5, 600, 2000, 3, 18, 14, 40, 2, 9, 1, 0)
		ON CONFLICT (at) DO NOTHING`)
	var crash int64
	_ = db.QueryRow(ctx, `INSERT INTO syld_crashes (kind, place, message, stack) VALUES ('job', 'health-test', 'boom', 'goroutine 1')
		RETURNING id`).Scan(&crash)

	s := New(db, nil, Config{SigningKey: "jwt-test-key", SecretKey: "test-secret-key", PlatformAccess: 10 * time.Minute}, nil)
	s.Watch = &watch.Watch{DB: db}
	s.Watch.Start(ctx)
	defer s.Watch.Stop()
	_ = s.Watch.Sample(ctx)
	s.Watch.Request("GET /api/v1/routers", 200, 5*time.Millisecond, "")

	call := func(role, path string) (int, map[string]any) {
		now := time.Now().Unix()
		tok := s.sign(claims{Sub: users[role], Typ: "access", Scp: scopePlatform, Ver: 0, Iat: now, Exp: now + 60, Jti: "j"})
		req := httptest.NewRequest("GET", "/api/v1"+path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}

	if code, _ := call("support", "/platform/health"); code != http.StatusForbidden {
		t.Fatalf("support staff saw Health: %d", code)
	}
	code, body := call("tech", "/platform/health")
	if code != 200 {
		t.Fatalf("tech: %d %v", code, body)
	}
	syld := body["syld"].(map[string]any)
	if syld["now"] == nil || len(syld["endpoints"].([]any)) == 0 || !body["postgres"].(map[string]any)["ok"].(bool) ||
		len(body["crashes"].([]any)) == 0 {
		t.Fatalf("health: %v", body)
	}
	code, body = call("tech", "/platform/health/history?range=7d")
	if code != 200 || body["range"] != "7d" || len(body["points"].([]any)) == 0 {
		t.Fatalf("history: %d %v", code, body)
	}
	if code, body = call("tech", "/platform/health/history?range=DROP"); code != 200 || body["range"] != "24h" {
		t.Fatalf("unknown range: %d %v", code, body)
	}
	code, body = call("tech", "/platform/health/crashes/"+strconv.FormatInt(crash, 10))
	if code != 200 || body["stack"] != "goroutine 1" {
		t.Fatalf("crash: %d %v", code, body)
	}
	if code, _ = call("tech", "/platform/health/crashes/x1"); code != 404 {
		t.Fatalf("bad crash id: %d", code)
	}
}
