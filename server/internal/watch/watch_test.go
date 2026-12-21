package watch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestReadingTheKernelsFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		p := filepath.Join(dir, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("stat", "cpu  100 0 50 800 50 0 0 0 0 0\ncpu0 1 2 3\n")
	write("meminfo", "MemTotal:        2000000 kB\nMemFree:          100000 kB\nMemAvailable:    1500000 kB\nSwapTotal:       1000 kB\nSwapFree:         400 kB\n")
	write("loadavg", "0.42 0.30 0.20 1/200 1234\n")
	write("self/status", "Name:\tsyld\nVmRSS:\t   12345 kB\n")
	old := procRoot
	procRoot = dir
	defer func() { procRoot = old }()

	busy, total := readCPU()
	if busy != 150 || total != 1000 { // idle and iowait aren't busy
		t.Fatalf("cpu: busy %d total %d", busy, total)
	}
	tot, used, swap := readMem()
	if tot != 2000000*1024 || used != 500000*1024 || swap != 600*1024 {
		t.Fatalf("mem: %d %d %d", tot, used, swap)
	}
	if readLoad() != 0.42 || readRSS() != 12345*1024 {
		t.Fatalf("load %v rss %v", readLoad(), readRSS())
	}
	if tot, used := disk(dir); tot == 0 || used == 0 || used > tot {
		t.Fatalf("disk: %d of %d", used, tot)
	}
}

func TestEndpointsAndCalls(t *testing.T) {
	w := &Watch{}
	w.Request("GET /api/v1/routers", 200, 20*time.Millisecond, "")
	w.Request("GET /api/v1/routers", 500, 30*time.Millisecond, "database: boom")
	w.Request("GET /api/v1/routers", 200, 2*time.Second, "")
	w.Request("GET /api/v1/routers/{id}/export", 200, 9*time.Second, "") // slow on purpose: not counted
	s := w.Snapshot()
	if len(s.Endpoints) != 2 {
		t.Fatalf("endpoints: %+v", s.Endpoints)
	}
	var r Endpoint
	for _, e := range s.Endpoints {
		if e.Route == "GET /api/v1/routers" {
			r = e
		}
	}
	if r.Calls != 3 || r.Errors != 1 || r.Slow != 1 || r.Max != 2000 {
		t.Fatalf("routers endpoint: %+v", r)
	}
	if len(s.Failed) != 1 || s.Failed[0].Message != "database: boom" || len(s.Slow) != 1 {
		t.Fatalf("calls: failed %+v slow %+v", s.Failed, s.Slow)
	}
	for i := 0; i < 50; i++ {
		w.Request("POST /api/v1/x", 503, time.Millisecond, "x")
	}
	if got := len(w.Snapshot().Failed); got != keepLast {
		t.Fatalf("failed calls kept: %d", got)
	}
}

// ---- with a database (syld's schema; TEST_DATABASE_URL) ------------------------------------------------------

func testDB(t *testing.T) *pgxpool.Pool {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	db, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := db.QueryRow(context.Background(), `SELECT to_regclass('syld_metrics') IS NOT NULL`).Scan(&ok); err != nil || !ok {
		db.Close()
		t.Skip("database without syld's schema")
	}
	t.Cleanup(db.Close)
	return db
}

func TestARunThatNeverStoppedIsACrash(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	var before int64
	_ = db.QueryRow(ctx, `SELECT COALESCE(max(id), 0) FROM syld_crashes`).Scan(&before)
	t.Cleanup(func() {
		_, _ = db.Exec(ctx, `DELETE FROM syld_crashes WHERE id > $1`, before)
		_, _ = db.Exec(ctx, `DELETE FROM syld_runs WHERE version LIKE 'test-%'`)
	})

	crash := filepath.Join(t.TempDir(), "crash.txt")
	first := &Watch{DB: db, Version: "test-1", CrashFile: crash}
	first.Start(ctx) // never stopped: as if killed
	if err := os.WriteFile(crash, []byte("fatal error: concurrent map writes\n\ngoroutine 1 [running]:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	second := &Watch{DB: db, Version: "test-2", CrashFile: crash}
	second.Start(ctx)
	second.Stop()

	var kind, place, msg, stack string
	if err := db.QueryRow(ctx, `SELECT kind, place, message, stack FROM syld_crashes WHERE id > $1 ORDER BY id DESC LIMIT 1`, before).
		Scan(&kind, &place, &msg, &stack); err != nil {
		t.Fatal(err)
	}
	if kind != "stopped" || place != "runtime" || !strings.HasSuffix(msg, "): fatal error: concurrent map writes") || !strings.Contains(stack, "goroutine 1") {
		t.Fatalf("crash: %q %q %q %q", kind, place, msg, stack)
	}
	var open int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM syld_runs WHERE version LIKE 'test-%' AND stopped_at IS NULL`).Scan(&open)
	if open != 0 {
		t.Fatalf("%d runs still open", open)
	}

	third := &Watch{DB: db, Version: "test-3", CrashFile: crash} // the clean stop above: nothing new
	var n1, n2 int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM syld_crashes`).Scan(&n1)
	third.Start(ctx)
	third.Stop()
	_ = db.QueryRow(ctx, `SELECT count(*) FROM syld_crashes`).Scan(&n2)
	if n1 != n2 {
		t.Fatal("a clean stop was recorded as a crash")
	}
}

func TestSamplesBecomeMinutes(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	w := &Watch{DB: db}
	w.Start(ctx)
	defer w.Stop()
	if err := w.Sample(ctx); err != nil {
		t.Fatal(err)
	}
	s := w.Snapshot()
	if s.Now == nil || !s.Now.DBOK || s.Now.MemTotal == 0 || s.Now.DiskTotal == 0 || s.Now.Goroutines == 0 {
		t.Fatalf("sample: %+v", s.Now)
	}
	// a minute's samples, written as one row
	start := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	w.mu.Lock()
	w.hour = []Sample{{At: start.Add(5 * time.Second), CPU: 10, MemUsed: 100, MemTotal: 1000, DiskUsed: 5, DiskTotal: 50},
		{At: start.Add(20 * time.Second), CPU: 30, MemUsed: 300, MemTotal: 1000, DiskUsed: 5, DiskTotal: 50}}
	w.minute.requests, w.minute.errors = 7, 1
	row := w.minuteRow(start.Add(time.Minute))
	w.mu.Unlock()
	if row == nil || row[1].(float64) != 20 || row[2].(int64) != 300 || row[9].(int) != 7 || row[10].(int) != 1 {
		t.Fatalf("minute: %v", row)
	}
	if w.minute.requests != 0 {
		t.Fatal("the minute's counters weren't reset")
	}
}

func TestAlertsOpenOnceAndResolveOnce(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	t.Cleanup(func() { _, _ = db.Exec(ctx, `DELETE FROM syld_alerts WHERE kind IN ('memory', 'disk')`) })
	_, _ = db.Exec(ctx, `DELETE FROM syld_alerts WHERE kind IN ('memory', 'disk')`)

	var sent []string
	w := &Watch{DB: db}
	a := &Alerts{W: w, Extra: []string{"ops@example.test"}, Site: "https://example.test",
		Send: func(_ context.Context, to []string, subject, _ string, lines []string) error {
			if len(to) == 0 || !strings.HasSuffix(lines[len(lines)-1], "/platform/health") {
				return errors.New("no recipients or no link")
			}
			if !strings.Contains(subject, "crashed") { // a crash another test left in the database is fair to report
				sent = append(sent, subject)
			}
			return nil
		}}
	fill := func(memPct uint64) {
		w.mu.Lock()
		w.hour = nil
		for i := 0; i < 4; i++ {
			w.hour = append(w.hour, Sample{At: time.Now(), MemUsed: memPct * 10, MemTotal: 1000, DiskUsed: 1, DiskTotal: 10, DBOK: true})
		}
		w.mu.Unlock()
	}
	fill(90)
	for i := 0; i < 3; i++ {
		if err := a.Check(ctx); err != nil {
			t.Fatal(err)
		}
	}
	fill(82) // between the lines: stays open, nothing sent
	_ = a.Check(ctx)
	fill(50)
	_ = a.Check(ctx)
	_ = a.Check(ctx)
	if len(sent) != 2 || sent[0] != "Syltech: Server memory is almost full" || sent[1] != "Syltech: Resolved: Server memory is almost full" {
		t.Fatalf("sent: %q", sent)
	}
	var open, closed int
	_ = db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE resolved_at IS NULL), count(*) FILTER (WHERE resolved_at IS NOT NULL)
		FROM syld_alerts WHERE kind = 'memory'`).Scan(&open, &closed)
	if open != 0 || closed != 1 {
		t.Fatalf("memory alerts: %d open, %d resolved", open, closed)
	}

	// an alert still open from before a restart isn't sent again
	fill(90)
	_ = a.Check(ctx)
	again := &Alerts{W: w, Send: a.Send, Extra: a.Extra, Site: a.Site}
	sent = nil
	_ = again.Check(ctx)
	if len(sent) != 0 {
		t.Fatalf("sent again after a restart: %q", sent)
	}
}
