package api

// Platform → Health: the server and syld as they are now (internal/watch keeps the last hour in memory), up to 30
// days of minutes from Postgres, crashes with their stack traces, and alerts sent. Super admins and tech staff.

import (
	"strconv"
	"time"

	"syltech/internal/watch"
)

func (s *Server) healthRoutes() {
	s.handle("GET /platform/health", platAuth, s.platformHealth)
	s.handle("GET /platform/health/history", platAuth, s.healthHistory)
	s.handle("GET /platform/health/crashes/{id}", platAuth, s.healthCrash)
}

type crashRow struct {
	ID      int64  `json:"id"`
	At      Time   `json:"at"`
	Kind    string `json:"kind"`
	Place   string `json:"place"`
	Message string `json:"message"`
}

type alertRow struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Opened   Time   `json:"opened_at"`
	Resolved *Time  `json:"resolved_at"`
}

type pgHealth struct {
	OK          bool    `json:"ok"`
	Size        int64   `json:"size"`
	Connections int     `json:"connections"`
	Longest     float64 `json:"longest_query_s"` // the longest query running now
	Version     string  `json:"version"`
}

func (s *Server) platformHealth(r *Request) (int, any, error) {
	ctx := r.Context()
	var snap watch.Snapshot
	if s.Watch != nil {
		snap = s.Watch.Snapshot()
	}
	pg := pgHealth{}
	err := s.DB.QueryRow(ctx, `SELECT pg_database_size(current_database()),
			(SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()),
			COALESCE((SELECT max(extract(epoch FROM now() - query_start)) FROM pg_stat_activity
				WHERE datname = current_database() AND state = 'active' AND pid <> pg_backend_pid()), 0)::float8,
			split_part(version(), ' on ', 1)`).Scan(&pg.Size, &pg.Connections, &pg.Longest, &pg.Version)
	pg.OK = err == nil

	crashes := []crashRow{}
	alerts := []alertRow{}
	runs := 0
	if pg.OK {
		rows, err := s.DB.Query(ctx, `SELECT id, at, kind, place, message FROM syld_crashes ORDER BY at DESC LIMIT 20`)
		if err != nil {
			return 0, nil, err
		}
		for rows.Next() {
			var c crashRow
			var at time.Time
			if err := rows.Scan(&c.ID, &at, &c.Kind, &c.Place, &c.Message); err != nil {
				rows.Close()
				return 0, nil, err
			}
			c.At = Time(at)
			crashes = append(crashes, c)
		}
		rows.Close()
		// open ones first, then the most recent
		rows, err = s.DB.Query(ctx, `SELECT id, kind, title, detail, opened_at, resolved_at FROM syld_alerts
			ORDER BY resolved_at IS NOT NULL, opened_at DESC LIMIT 20`)
		if err != nil {
			return 0, nil, err
		}
		for rows.Next() {
			var a alertRow
			var opened time.Time
			var resolved *time.Time
			if err := rows.Scan(&a.ID, &a.Kind, &a.Title, &a.Detail, &opened, &resolved); err != nil {
				rows.Close()
				return 0, nil, err
			}
			a.Opened = Time(opened)
			if resolved != nil {
				t := Time(*resolved)
				a.Resolved = &t
			}
			alerts = append(alerts, a)
		}
		rows.Close()
		_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM syld_runs WHERE started_at > now() - interval '7 days'`).Scan(&runs)
	}
	return 200, map[string]any{"syld": snap, "postgres": pg, "crashes": crashes, "alerts": alerts, "starts_7d": runs}, nil
}

// history: the stored minutes over a range, in buckets small enough to chart (about 150–300 points).
var ranges = map[string][2]string{ // range: [how far back, bucket]
	"24h": {"24 hours", "5 minutes"},
	"7d":  {"7 days", "1 hour"},
	"30d": {"30 days", "4 hours"},
}

type historyPoint struct {
	At        Time    `json:"at"`
	CPU       float64 `json:"cpu"`
	CPUMax    float64 `json:"cpu_max"`
	MemUsed   int64   `json:"mem_used"`
	MemTotal  int64   `json:"mem_total"`
	DiskUsed  int64   `json:"disk_used"`
	DiskTotal int64   `json:"disk_total"`
	SyldMem   int64   `json:"syld_mem"`
	Requests  int64   `json:"requests"`
	Errors    int64   `json:"errors"`
	Slow      int64   `json:"slow"`
}

func (s *Server) healthHistory(r *Request) (int, any, error) {
	key := r.URL.Query().Get("range")
	rg, ok := ranges[key]
	if !ok {
		key, rg = "24h", ranges["24h"]
	}
	rows, err := s.DB.Query(r.Context(), `SELECT date_bin($1::interval, at, '2000-01-01'::timestamptz) AS b,
			avg(cpu)::float8, max(cpu)::float8, max(mem_used), max(mem_total), max(disk_used), max(disk_total), max(syld_mem),
			sum(requests), sum(errors), sum(slow)
		FROM syld_metrics WHERE at > now() - $2::interval GROUP BY b ORDER BY b`, rg[1], rg[0])
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	points := []historyPoint{}
	for rows.Next() {
		var p historyPoint
		var at time.Time
		if err := rows.Scan(&at, &p.CPU, &p.CPUMax, &p.MemUsed, &p.MemTotal, &p.DiskUsed, &p.DiskTotal, &p.SyldMem,
			&p.Requests, &p.Errors, &p.Slow); err != nil {
			return 0, nil, err
		}
		p.At = Time(at)
		p.CPU = float64(int64(p.CPU*10+0.5)) / 10
		points = append(points, p)
	}
	return 200, map[string]any{"range": key, "bucket": rg[1], "points": points}, rows.Err()
}

func (s *Server) healthCrash(r *Request) (int, any, error) {
	var c crashRow
	var at time.Time
	var stack string
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, nil, Fail(404, "not_found", "That crash isn't on record.")
	}
	err = s.DB.QueryRow(r.Context(), `SELECT id, at, kind, place, message, stack FROM syld_crashes WHERE id = $1`,
		id).Scan(&c.ID, &at, &c.Kind, &c.Place, &c.Message, &stack)
	if err != nil {
		return 0, nil, Fail(404, "not_found", "That crash isn't on record (crashes are kept 90 days).")
	}
	c.At = Time(at)
	return 200, map[string]any{"crash": c, "stack": stack}, nil
}
