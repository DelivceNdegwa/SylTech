package api

// Service availability → Customers (apps/devices/api.py): who's online, how healthy, what needs attention; the Live
// monitor; and the staff speed tests. The live picture is the collector's memory in this same process (no Redis, no
// HTTP hop); issues and speed tests are rows in Postgres. The router side (finding the login, reading its queue, test
// logins, cutting a session) is in internal/routers.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/live"
	"syltech/internal/messages"
)

var (
	liveKinds     = roles{"all": true, "pppoe": true, "hotspot": true}
	sessionKinds  = roles{"pppoe": true, "hotspot": true}
	speedRoles    = []string{"owner", "admin", "technician", "support"}
	issueKinds    = []string{"paid_offline", "reconnects", "weak_signal", "no_limit", "over_plan", "after_expiry", "sharing"}
	summaryCache  = newCache[map[string]any](2000)
	monitorStates = roles{"all": true, "online": true, "offline": true, "offline3d": true, "near": true, "disabled": true, "unknown": true}
)

const (
	monitorCap     = 20000 // accounts read for one view; far beyond a small ISP
	testLoginFor   = 30    // minutes a package's test login lives on the routers
	summaryFor     = 20 * time.Second
	routersWatched = 500
)

func (s *Server) deviceRoutes() {
	s.handle("GET /analytics/live", ispAuth, s.liveSummary)
	s.handle("GET /analytics/live/issues", ispAuth, s.liveIssues)
	s.handle("GET /analytics/live/devices", ispAuth, s.liveDevices)
	s.handle("GET /analytics/live/subscriber/{id}", ispAuth, s.liveSubscriber)
	s.handle("GET /analytics/live/monitor", ispAuth, s.liveMonitor)
	s.handle("POST /analytics/live/monitor/disconnect", ispAuth, s.disconnectSession)
	s.handle("POST /analytics/live/speed-tests", ispAuth, s.startSpeedTest)
	s.handle("GET /analytics/live/speed-tests", ispAuth, s.listSpeedTests)
	s.handle("GET /analytics/live/speed-tests/{id}", ispAuth, s.getSpeedTest)
	s.handle("POST /analytics/live/speed-tests/{id}/run", ispAuth, s.runSpeedTest)
	s.handle("POST /analytics/live/speed-tests/{id}/result", ispAuth, s.speedTestResult)
	s.handle("POST /customer/me/services/{sub}/speed-test", public, s.custSpeedTest)
	s.handle("POST /customer/me/speed-tests/{id}/result", public, s.custSpeedResult)
	s.handle("GET /customer/me/services/{sub}/speed-tests", public, s.custSpeedTests)
}

// ---- the live picture -------------------------------------------------------------------------------------------

// liveRow is one session as the pages show it: the collector's row and the router it's on.
type liveRow struct {
	live.Row
	RouterID string `json:"router_id"`
	Router   string `json:"router"`
	Site     string `json:"site"`
}

func (x *liveRow) label() string {
	if x.Name != "" {
		return x.Name
	}
	return x.Login
}

// liveRows: every session on this ISP's online routers (in name order), of one kind.
func (s *Server) liveRows(ctx context.Context, isp, kind, site string, router *string) ([]liveRow, int, int, error) {
	rows, err := s.DB.Query(ctx, `SELECT id::text FROM routers_router WHERE isp_id = $1 AND enabled AND status = 'online'
		AND ($2::uuid IS NULL OR id = $2) AND ($3 = '' OR site = $3) ORDER BY name LIMIT $4`, isp, router, site, routersWatched)
	if err != nil {
		return nil, 0, 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || s.Live == nil {
		return []liveRow{}, 0, len(ids), err
	}
	states := s.Live.States(ids)
	out := []liveRow{}
	for _, id := range ids {
		st, ok := states[id]
		if !ok {
			continue
		}
		for _, r := range st.Rows {
			if kind == "all" || r.Kind == kind {
				if r.Issues == nil {
					r.Issues = []string{}
				}
				out = append(out, liveRow{Row: r, RouterID: st.Router, Router: st.RouterName, Site: st.Site})
			}
		}
	}
	return out, len(states), len(ids), nil
}

// liveFilter reads the filters every live page shares.
func liveFilter(r *Request) (kind, site string, router *string, err error) {
	if kind, err = r.queryChoice("kind", "all", liveKinds); err != nil {
		return
	}
	site = r.URL.Query().Get("site")
	if err = checkText("site", &site, false, 0, 120); err != nil {
		return
	}
	if v := r.URL.Query().Get("router"); v != "" {
		if !isUUID(v) {
			return "", "", nil, invalid("router", "Input should be a valid UUID")
		}
		v = strings.ToLower(v)
		router = &v
	}
	return
}

// pyISO is Python's datetime.isoformat() of a UTC time: "+00:00", microseconds only when there are any.
func pyISO(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond()/1000 == 0 {
		return t.Format("2006-01-02T15:04:05+00:00")
	}
	return t.Format("2006-01-02T15:04:05.000000+00:00")
}

func (s *Server) liveSummary(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	kind, site, router, err := liveFilter(r)
	if err != nil {
		return 0, nil, err
	}
	key := fmt.Sprintf("%s:%s:%s:%s", t.ISP.ID, kind, site, deref(router))
	if out, ok := summaryCache.get(key); ok {
		return 200, out, nil
	}
	ctx := r.Context()
	rows, fresh, routers, err := s.liveRows(ctx, t.ISP.ID, kind, site, router)
	if err != nil {
		return 0, nil, err
	}
	now := time.Now()
	// open issues: Postgres counts them (custissue_isp_open_idx), one query for the totals and one per kind
	const where = ` FROM devices_customerissue i JOIN subscribers_subscriber s ON s.id = i.subscriber_id
		LEFT JOIN routers_router r ON r.id = i.router_id WHERE i.isp_id = $1 AND i.ended_at IS NULL
		AND ($2 = 'all' OR s.kind = $2) AND ($3::uuid IS NULL OR i.router_id = $3) AND ($3::uuid IS NOT NULL OR $4 = '' OR r.site = $4)`
	var unhealthy, anomalies int
	if err := s.DB.QueryRow(ctx, `SELECT count(DISTINCT i.subscriber_id) FILTER (WHERE NOT i.anomaly),
		count(*) FILTER (WHERE i.anomaly)`+where, t.ISP.ID, kind, router, site).Scan(&unhealthy, &anomalies); err != nil {
		return 0, nil, err
	}
	kq, err := s.DB.Query(ctx, `SELECT i.kind, count(*)`+where+` GROUP BY i.kind`, t.ISP.ID, kind, router, site)
	if err != nil {
		return 0, nil, err
	}
	byKind := map[string]int{}
	for _, k := range issueKinds {
		byKind[k] = 0
	}
	for kq.Next() {
		var k string
		var n int
		if err := kq.Scan(&k, &n); err != nil {
			kq.Close()
			return 0, nil, err
		}
		if _, ok := byKind[k]; ok {
			byKind[k] = n
		}
	}
	if err := kq.Err(); err != nil {
		return 0, nil, err
	}
	paying := 0
	if kind != "hotspot" { // paying home customers: the ones that should be online
		if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM subscribers_subscriber s LEFT JOIN routers_router r ON r.id = s.router_id
			WHERE s.isp_id = $1 AND s.kind = 'pppoe' AND s.package_id IS NOT NULL AND s.expires_at > $2 AND NOT s.is_disabled
			AND ($3::uuid IS NULL OR s.router_id = $3) AND ($3::uuid IS NOT NULL OR $4 = '' OR r.site = $4)`,
			t.ISP.ID, now, router, site).Scan(&paying); err != nil {
			return 0, nil, err
		}
	}
	type named struct {
		Name string `json:"name"`
		N    int    `json:"n"`
	}
	type siteOut struct {
		Name     string `json:"name"`
		Online   int    `json:"online"`
		Problems int    `json:"problems"`
	}
	var pppoe, hotspot, unknown int
	makers, signal := []named{}, map[string]int{"good": 0, "fair": 0, "weak": 0}
	sites := []*siteOut{}
	siteAt := map[string]*siteOut{}
	for i := range rows {
		x := &rows[i]
		switch x.Kind {
		case "pppoe":
			pppoe++
		case "hotspot":
			hotspot++
			if x.Sub != nil && kind != "pppoe" {
				paying++
			}
		}
		if x.Sub == nil {
			unknown++
		}
		if x.Maker != "" {
			found := false
			for j := range makers {
				if makers[j].Name == x.Maker {
					makers[j].N++
					found = true
				}
			}
			if !found {
				makers = append(makers, named{x.Maker, 1})
			}
		}
		if x.Signal != nil {
			switch {
			case *x.Signal >= -65:
				signal["good"]++
			case *x.Signal >= -75:
				signal["fair"]++
			default:
				signal["weak"]++
			}
		}
		name := x.Site
		if name == "" {
			name = x.Router
		}
		e := siteAt[name]
		if e == nil {
			e = &siteOut{Name: name}
			siteAt[name] = e
			sites = append(sites, e)
		}
		e.Online++
		if len(x.Issues) > 0 {
			e.Problems++
		}
	}
	sort.SliceStable(makers, func(i, j int) bool { return makers[i].N > makers[j].N })
	sort.SliceStable(sites, func(i, j int) bool { return sites[i].Online > sites[j].Online })
	var health *float64
	if paying > 0 {
		h := math.Round(1000*(1-float64(unhealthy)/float64(paying))) / 10
		health = &h
	}
	out := map[string]any{
		"at": pyISO(now), "routers_reporting": fresh, "routers": routers,
		"online": len(rows), "online_pppoe": pppoe, "online_hotspot": hotspot, "not_in_syltech": unknown,
		"paying": paying, "health": health, "unhealthy": unhealthy, "anomalies": anomalies, "by_kind": byKind,
		"makers": makers[:min(len(makers), 8)], "signal": signal, "by_site": sites[:min(len(sites), 12)],
	}
	summaryCache.set(key, out, summaryFor)
	return 200, out, nil
}

// ---- issues ---------------------------------------------------------------------------------------------------------

// evidence is an issue's JSON as stored, numbers kept as written ("12.0" stays "12.0", as Python printed it).
type evidence map[string]any

func readEvidence(raw []byte) evidence {
	ev := evidence{}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	_ = d.Decode(&ev)
	return ev
}

// py: a value as Python's str() prints it.
func py(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case bool:
		if x {
			return "True"
		}
		return "False"
	case string:
		return x
	default:
		return fmt.Sprint(x)
	}
}

func (ev evidence) get(k string, def any) any {
	if v, ok := ev[k]; ok {
		return v
	}
	return def
}

func pyTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	case json.Number:
		f, _ := x.Float64()
		return f != 0
	}
	return true
}

var issueLabels = map[string]string{"paid_offline": "Paid but not connected", "reconnects": "Keeps reconnecting",
	"weak_signal": "Weak Wi-Fi signal", "no_limit": "No speed limit on the router", "over_plan": "Getting more than their plan",
	"after_expiry": "Online after the package ended", "sharing": "More devices than the package allows"}

// issueWords: the problem in plain words, as an ISP would say it on the phone.
func issueWords(kind string, ev evidence) string {
	switch kind {
	case "paid_offline":
		if seen, ok := ev["last_seen"].(string); ok && seen != "" {
			if at, err := time.Parse(time.RFC3339Nano, seen); err == nil {
				return "Paid, but not connected since " + at.In(messages.Nairobi).Format("Mon 02 Jan, 15:04")
			}
		}
		return "Paid, but hasn't connected yet"
	case "reconnects":
		return fmt.Sprintf("Reconnected %s times in the last hour", py(ev.get("times", 3)))
	case "weak_signal":
		ap := ""
		if pyTruthy(ev["ap"]) {
			ap = " on " + py(ev["ap"])
		}
		return fmt.Sprintf("Weak Wi-Fi signal (%s dBm)%s", py(ev["signal"]), ap)
	case "no_limit":
		return "Online with no speed limit on the router"
	case "over_plan":
		return fmt.Sprintf("Getting %s Mbps on a %s Mbps plan", py(ev["mbps"]), py(ev["plan_mbps"]))
	case "after_expiry":
		return "Still online after their package ended"
	case "sharing":
		return fmt.Sprintf("Logged in from %s places at once", py(ev.get("sessions", 2)))
	}
	return issueLabels[kind]
}

type issueOut struct {
	ID           int64           `json:"id"`
	Kind         string          `json:"kind"`
	Anomaly      bool            `json:"anomaly"`
	Text         string          `json:"text"`
	StartedAt    Time            `json:"started_at"`
	EndedAt      *Time           `json:"ended_at"`
	SubscriberID string          `json:"subscriber_id"`
	Customer     string          `json:"customer"`
	CustomerKind string          `json:"customer_kind"`
	Phone        string          `json:"phone"`
	Router       string          `json:"router"`
	Evidence     json.RawMessage `json:"evidence"`
}

const issueCols = `i.id, i.kind, i.anomaly, i.started_at, i.ended_at, i.subscriber_id::text,
	COALESCE(NULLIF(s.full_name, ''), NULLIF(s.username, ''), NULLIF(s.phone, ''), s.mac_address), s.kind, s.phone,
	COALESCE(r.name, ''), i.evidence`

func scanIssue(row pgx.CollectableRow) (issueOut, error) {
	var o issueOut
	var started time.Time
	var ended *time.Time
	if err := row.Scan(&o.ID, &o.Kind, &o.Anomaly, &started, &ended, &o.SubscriberID, &o.Customer, &o.CustomerKind,
		&o.Phone, &o.Router, &o.Evidence); err != nil {
		return o, err
	}
	o.StartedAt, o.EndedAt = Time(started), timePtr(ended)
	o.Text = issueWords(o.Kind, readEvidence(o.Evidence))
	return o, nil
}

func (s *Server) liveIssues(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	kind, site, router, err := liveFilter(r)
	if err != nil {
		return 0, nil, err
	}
	group, err := r.queryChoice("group", "all", roles{"unhealthy": true, "anomalies": true, "all": true})
	if err != nil {
		return 0, nil, err
	}
	status, err := r.queryChoice("status", "open", roles{"open": true, "closed": true})
	if err != nil {
		return 0, nil, err
	}
	before, err := r.queryInt64("before")
	if err != nil {
		return 0, nil, err
	}
	page, err := r.queryInt("page", 0, 1, 10000)
	if err != nil {
		return 0, nil, err
	}
	limit, err := r.queryInt("limit", 25, 1, 100)
	if err != nil {
		return 0, nil, err
	}
	const where = ` FROM devices_customerissue i JOIN subscribers_subscriber s ON s.id = i.subscriber_id
		LEFT JOIN routers_router r ON r.id = i.router_id WHERE i.isp_id = $1 AND (i.ended_at IS NULL) = ($2 = 'open')
		AND ($3 = 'all' OR i.anomaly = ($3 = 'anomalies')) AND ($4 = 'all' OR s.kind = $4)
		AND ($5::uuid IS NULL OR i.router_id = $5) AND ($5::uuid IS NOT NULL OR $6 = '' OR r.site = $6)`
	args := []any{t.ISP.ID, status, group, kind, router, site}
	ctx := r.Context()
	collect := func(rows pgx.Rows, err error) ([]issueOut, error) {
		if err != nil {
			return nil, err
		}
		items, err := pgx.CollectRows(rows, scanIssue)
		if items == nil {
			items = []issueOut{}
		}
		return items, err
	}
	if page > 0 {
		var total int
		if err := s.DB.QueryRow(ctx, `SELECT count(*)`+where, args...).Scan(&total); err != nil {
			return 0, nil, err
		}
		items, err := collect(s.DB.Query(ctx, `SELECT `+issueCols+where+` ORDER BY i.id DESC LIMIT $7 OFFSET $8`,
			append(args, limit, (page-1)*limit)...))
		return 200, map[string]any{"items": items, "next": nil, "total": total, "page": page}, err
	}
	items, err := collect(s.DB.Query(ctx, `SELECT `+issueCols+where+` AND ($7::bigint IS NULL OR i.id < $7)
		ORDER BY i.id DESC LIMIT $8`, append(args, before, limit+1)...))
	if err != nil {
		return 0, nil, err
	}
	var next *int64
	if len(items) > limit {
		items = items[:limit]
		next = &items[limit-1].ID
	}
	return 200, map[string]any{"items": items, "next": next, "total": nil, "page": nil}, nil
}

// ---- who's online -----------------------------------------------------------------------------------------------

func matches(term string, fields ...string) bool {
	return strings.Contains(strings.ToLower(strings.Join(fields, " ")), term)
}

func (s *Server) liveDevices(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	kind, site, router, err := liveFilter(r)
	if err != nil {
		return 0, nil, err
	}
	term := r.URL.Query().Get("q")
	if err := checkText("q", &term, false, 0, 60); err != nil {
		return 0, nil, err
	}
	problems := r.queryBool("problems")
	page, err := r.queryInt("page", 1, 1, 1000)
	if err != nil {
		return 0, nil, err
	}
	size, err := r.queryInt("page_size", 50, 10, 100)
	if err != nil {
		return 0, nil, err
	}
	rows, _, _, err := s.liveRows(r.Context(), t.ISP.ID, kind, site, router)
	if err != nil {
		return 0, nil, err
	}
	term = strings.ToLower(strings.TrimSpace(term))
	picked := rows[:0]
	for _, x := range rows {
		if term != "" && !matches(term, x.Name, x.Login, x.MAC, x.IP, x.Device, x.Maker) {
			continue
		}
		if problems && len(x.Issues) == 0 {
			continue
		}
		picked = append(picked, x)
	}
	sort.SliceStable(picked, func(i, j int) bool { // people with a problem first, then customers, then by name
		a, b := &picked[i], &picked[j]
		if (len(a.Issues) == 0) != (len(b.Issues) == 0) {
			return len(a.Issues) > 0
		}
		if (a.Sub == nil) != (b.Sub == nil) {
			return a.Sub != nil
		}
		return strings.ToLower(a.label()) < strings.ToLower(b.label())
	})
	return 200, map[string]any{"items": pageOf(picked, page, size), "total": len(picked), "page": page, "page_size": size}, nil
}

func pageOf[T any](list []T, page, size int) []T {
	start := (page - 1) * size
	if start >= len(list) {
		return []T{}
	}
	return list[start:min(start+size, len(list))]
}

func (s *Server) liveSubscriber(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.sub_id", "Input should be a valid UUID")
	}
	ctx := r.Context()
	var subID string
	var router *string
	var seen *time.Time
	err = s.DB.QueryRow(ctx, `SELECT id::text, router_id::text, last_seen_at FROM subscribers_subscriber WHERE isp_id = $1 AND id = $2`,
		t.ISP.ID, strings.ToLower(id)).Scan(&subID, &router, &seen)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, notFound("No such subscriber.")
	}
	if err != nil {
		return 0, nil, err
	}
	rows, _, _, err := s.liveRows(ctx, t.ISP.ID, "all", "", router)
	if err != nil {
		return 0, nil, err
	}
	mine := []liveRow{}
	for _, x := range rows {
		if x.Sub != nil && *x.Sub == subID {
			mine = append(mine, x)
		}
	}
	q, err := s.DB.Query(ctx, `SELECT id, kind, anomaly, started_at, evidence FROM devices_customerissue
		WHERE subscriber_id = $1 AND ended_at IS NULL ORDER BY id DESC LIMIT 10`, subID)
	if err != nil {
		return 0, nil, err
	}
	open, err := pgx.CollectRows(q, func(row pgx.CollectableRow) (map[string]any, error) {
		var id int64
		var kind string
		var anomaly bool
		var started time.Time
		var ev []byte
		err := row.Scan(&id, &kind, &anomaly, &started, &ev)
		return map[string]any{"id": id, "kind": kind, "anomaly": anomaly, "text": issueWords(kind, readEvidence(ev)),
			"started_at": Time(started)}, err
	})
	if err != nil {
		return 0, nil, err
	}
	if open == nil {
		open = []map[string]any{}
	}
	return 200, map[string]any{"online": len(mine) > 0, "sessions": mine[:min(len(mine), 5)], "last_seen_at": timePtr(seen),
		"issues": open}, nil
}

// ---- the Live monitor: every account of one kind, online or not --------------------------------------------------

type monRow struct {
	Sub        *string `json:"sub"`
	Kind       string  `json:"kind"`
	Name       string  `json:"name"`
	Login      string  `json:"login"`
	Phone      string  `json:"phone"`
	IP         string  `json:"ip"`
	MAC        string  `json:"mac"`
	Device     string  `json:"device"`
	Uptime     *int    `json:"uptime"`
	Router     string  `json:"router"`
	RouterID   *string `json:"router_id"`
	DownBytes  int64   `json:"down_bytes"`
	UpBytes    int64   `json:"up_bytes"`
	DownBps    int64   `json:"down_bps"`
	UpBps      int64   `json:"up_bps"`
	PlanKbps   *int    `json:"plan_kbps"`
	Package    string  `json:"package"`
	PlanUpKbps *int    `json:"plan_up_kbps"`
	Sessions   int     `json:"sessions"`
	State      string  `json:"state"`
	Online     bool    `json:"online"`
	ExpiresAt  *Time   `json:"expires_at"`
	LastSeenAt *Time   `json:"last_seen_at"`
	Issues     int     `json:"issues"`
	Near       bool    `json:"near"`
	Offline3d  bool    `json:"offline3d"`
}

func deviceOf(x *live.Row) string {
	if x.Device != "" {
		return x.Device
	}
	return x.Maker
}

func (s *Server) monitorRows(ctx context.Context, isp, kind string, router *string, now time.Time) ([]monRow, int, int, error) {
	sessions, fresh, total, err := s.liveRows(ctx, isp, kind, "", router)
	if err != nil {
		return nil, 0, 0, err
	}
	bySub := map[string][]*liveRow{}
	online := []string{}
	for i := range sessions {
		if x := &sessions[i]; x.Sub != nil {
			if _, ok := bySub[*x.Sub]; !ok {
				online = append(online, *x.Sub)
			}
			bySub[*x.Sub] = append(bySub[*x.Sub], x)
		}
	}
	// accounts seen on this router, and whoever is online there now
	q, err := s.DB.Query(ctx, `SELECT s.id::text, s.kind, s.full_name, s.username, s.mac_address, s.phone, s.expires_at,
		s.is_disabled, s.last_seen_at, s.package_id IS NOT NULL, COALESCE(p.name, ''), b.download_kbps, b.upload_kbps
		FROM subscribers_subscriber s LEFT JOIN packages_package p ON p.id = s.package_id
		LEFT JOIN packages_bandwidth b ON b.id = p.bandwidth_id
		WHERE s.isp_id = $1 AND ($2 = 'all' OR s.kind = $2) AND ($3::uuid IS NULL OR s.router_id = $3 OR s.id = ANY($4::uuid[]))
		ORDER BY s.username LIMIT $5`, isp, kind, router, online, monitorCap)
	if err != nil {
		return nil, 0, 0, err
	}
	defer q.Close()
	stale := now.Add(-72 * time.Hour)
	rows := []monRow{}
	for q.Next() {
		var x monRow
		var id, username, mac string
		var expires, seen *time.Time
		var disabled, hasPkg bool
		var down, up *int
		if err := q.Scan(&id, &x.Kind, &x.Name, &username, &mac, &x.Phone, &expires, &disabled, &seen, &hasPkg,
			&x.Package, &down, &up); err != nil {
			return nil, 0, 0, err
		}
		sess := bySub[id]
		x.Sub, x.Login, x.MAC = &id, username, mac
		if x.Login == "" {
			x.Login = mac
		}
		if len(sess) > 0 {
			first := sess[0]
			x.IP, x.Device, x.Router, x.RouterID = first.IP, deviceOf(&first.Row), first.Router, &first.RouterID
			uptime := first.Uptime
			x.Uptime = &uptime
			if first.MAC != "" {
				x.MAC = first.MAC
			}
		}
		for _, v := range sess {
			x.DownBytes += v.DownBytes
			x.UpBytes += v.UpBytes
			x.DownBps += v.DownBps
			x.UpBps += v.UpBps
			x.Issues += len(v.Issues)
		}
		if hasPkg && down != nil {
			x.PlanKbps = down
			if *down != 0 {
				x.PlanUpKbps = up
			}
		}
		x.State = subState(x.Kind, disabled, expires, now)
		x.Online, x.Sessions = len(sess) > 0, len(sess)
		x.ExpiresAt, x.LastSeenAt = timePtr(expires), timePtr(seen)
		if x.Online {
			x.LastSeenAt = timePtr(&now)
		}
		x.Near = x.Online && x.PlanKbps != nil && *x.PlanKbps != 0 && float64(x.DownBps) >= float64(*x.PlanKbps)*1000*0.9
		x.Offline3d = !x.Online && (seen == nil || seen.Before(stale))
		rows = append(rows, x)
	}
	if err := q.Err(); err != nil {
		return nil, 0, 0, err
	}
	for i := range sessions { // on the router but not a Syltech customer (added by hand, or an old account)
		v := &sessions[i]
		if v.Sub != nil {
			continue
		}
		uptime, routerID := v.Uptime, v.RouterID
		rows = append(rows, monRow{Kind: v.Kind, Login: v.Login, IP: v.IP, MAC: v.MAC, Device: deviceOf(&v.Row), Uptime: &uptime,
			Router: v.Router, RouterID: &routerID, DownBytes: v.DownBytes, UpBytes: v.UpBytes, DownBps: v.DownBps, UpBps: v.UpBps,
			PlanKbps: v.PlanKbps, Sessions: 1, State: "unknown", Online: true, LastSeenAt: timePtr(&now), Issues: len(v.Issues)})
	}
	return rows, fresh, total, nil
}

func (x *monRow) pick(status string) bool {
	switch status {
	case "online":
		return x.Online
	case "offline":
		return !x.Online
	case "offline3d":
		return x.Offline3d
	case "near":
		return x.Near
	case "disabled":
		return x.State == "disabled" || x.State == "expired"
	case "unknown":
		return x.Sub == nil
	}
	return true
}

func (s *Server) liveMonitor(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	kind, _, router, err := liveFilter(r)
	if err != nil {
		return 0, nil, err
	}
	status, err := r.queryChoice("status", "all", monitorStates)
	if err != nil {
		return 0, nil, err
	}
	term := r.URL.Query().Get("q")
	if err := checkText("q", &term, false, 0, 60); err != nil {
		return 0, nil, err
	}
	page, err := r.queryInt("page", 1, 1, 1000)
	if err != nil {
		return 0, nil, err
	}
	size, err := r.queryInt("page_size", 50, 10, 5000)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	now := time.Now()
	rows, fresh, total, err := s.monitorRows(ctx, t.ISP.ID, kind, router, now)
	if err != nil {
		return 0, nil, err
	}
	sum := map[string]int64{"accounts": 0, "online": 0, "offline": 0, "offline3d": 0, "near": 0, "unknown": 0,
		"disabled": 0, "down_bps": 0, "up_bps": 0, "down_bytes": 0, "up_bytes": 0, "traffic_bytes": 0, "sessions": 0}
	for i := range rows {
		x := &rows[i]
		if x.Sub != nil {
			sum["accounts"]++
		} else {
			sum["unknown"]++
		}
		if x.Online {
			sum["online"]++
			sum["down_bps"] += x.DownBps
			sum["up_bps"] += x.UpBps
			sum["traffic_bytes"] += x.DownBytes + x.UpBytes
			sum["down_bytes"] += x.DownBytes
			sum["up_bytes"] += x.UpBytes
			sum["sessions"] += int64(x.Sessions)
		} else {
			sum["offline"]++
		}
		if x.Offline3d {
			sum["offline3d"]++
		}
		if x.Near {
			sum["near"]++
		}
		if x.State == "disabled" || x.State == "expired" {
			sum["disabled"]++
		}
	}
	rq, err := s.DB.Query(ctx, `SELECT id::text, name, status, site FROM routers_router WHERE isp_id = $1 AND enabled
		AND ($2 = 'all' OR mode IN ($2, 'both')) ORDER BY name LIMIT 100`, t.ISP.ID, kind)
	if err != nil {
		return 0, nil, err
	}
	routers, err := pgx.CollectRows(rq, func(row pgx.CollectableRow) (map[string]any, error) {
		var id, name, st, site string
		err := row.Scan(&id, &name, &st, &site)
		return map[string]any{"id": id, "name": name, "status": st, "site": site}, err
	})
	if err != nil {
		return 0, nil, err
	}
	if routers == nil {
		routers = []map[string]any{}
	}
	term = strings.ToLower(strings.TrimSpace(term))
	picked := rows[:0]
	for _, x := range rows {
		if x.pick(status) && (term == "" || matches(term, x.Name, x.Login, x.Phone, x.MAC, x.IP, x.Package)) {
			picked = append(picked, x)
		}
	}
	sort.SliceStable(picked, func(i, j int) bool { // online first, busiest first, then by name
		a, b := &picked[i], &picked[j]
		if a.Online != b.Online {
			return a.Online
		}
		if a.DownBps != b.DownBps {
			return a.DownBps > b.DownBps
		}
		an, bn := a.Name, b.Name
		if an == "" {
			an = a.Login
		}
		if bn == "" {
			bn = b.Login
		}
		return strings.ToLower(an) < strings.ToLower(bn)
	})
	// just restarted (an update): routers are still re-dialling their tunnels, so "not reporting" means "reconnecting"
	restarted := s.Watch != nil && s.Watch.Since() > 0 && s.Watch.Since() < 5*time.Minute
	return 200, map[string]any{"summary": sum, "routers": routers, "watched": fresh, "router_count": total, "restarted": restarted,
		"items": pageOf(picked, page, size), "total": len(picked), "page": page, "page_size": size}, nil
}

// disconnectSession cuts one live session. The device usually reconnects straight away; this clears a stuck one.
func (s *Server) disconnectSession(r *Request) (int, any, error) {
	var in struct {
		RouterID *string `json:"router_id"`
		Kind     *string `json:"kind"`
		Login    *string `json:"login"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	switch {
	case in.RouterID == nil:
		return 0, nil, invalid("router_id", "Field required")
	case !isUUID(*in.RouterID):
		return 0, nil, invalid("router_id", "Input should be a valid UUID")
	case in.Kind == nil:
		return 0, nil, invalid("kind", "Field required")
	case !sessionKinds[*in.Kind]:
		return 0, nil, invalid("kind", "Input should be 'pppoe' or 'hotspot'")
	}
	if err := checkText("login", in.Login, true, 1, 64); err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r, speedRoles...)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	id := strings.ToLower(*in.RouterID)
	var name string
	err = s.DB.QueryRow(ctx, `SELECT name FROM routers_router WHERE isp_id = $1 AND id = $2`, t.ISP.ID, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, notFound("No such router.")
	}
	if err != nil {
		return 0, nil, err
	}
	if err := s.auditIn(r, s.DB, "router.session_cut", &t.ISP.ID, "Router", id, name, map[string]any{"login": *in.Login}); err != nil {
		return 0, nil, err
	}
	s.later("disconnect", func(ctx context.Context) error { return s.Routers.Disconnect(ctx, id, *in.Kind, *in.Login) })
	return 200, map[string]bool{"ok": true}, nil
}

// later runs a router job in the background (none in tests).
func (s *Server) later(what string, job func(ctx context.Context) error) {
	if s.Routers == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		if err := job(ctx); err != nil {
			slog.Warn(what+" failed", "err", err)
		}
	}()
}

// ---- speed tests --------------------------------------------------------------------------------------------------

type speedOut struct {
	ID       int64           `json:"id"`
	Target   string          `json:"target"`
	Source   string          `json:"source"`
	Kind     string          `json:"kind"`
	Login    string          `json:"login"`
	Status   string          `json:"status"`
	Sub      any             `json:"subscriber"`
	Pkg      any             `json:"package"`
	Router   string          `json:"router"`
	Plan     map[string]*int `json:"plan"`
	Down     *int            `json:"down_kbps"`
	Up       *int            `json:"up_kbps"`
	PeakDown *int            `json:"peak_down_kbps"`
	PeakUp   *int            `json:"peak_up_kbps"`
	Latency  *int            `json:"latency_ms"`
	Jitter   *int            `json:"jitter_ms"`
	Server   string          `json:"server"`
	RPeak    *int            `json:"router_peak_down_kbps"`
	RDown    *int            `json:"router_down_kbps"`
	Check    string          `json:"router_check"`
	Samples  json.RawMessage `json:"samples"`
	Created  Time            `json:"created_at"`
	Network  json.RawMessage `json:"network"`
	Finished *Time           `json:"finished_at"`

	note     string
	finished *time.Time
}

const speedCols = `SELECT t.id, t.target, t.source, t.kind, t.login, t.status, t.subscriber_id::text, s.full_name, s.username,
	t.package_id::text, p.name, COALESCE(r.name, ''), t.plan_down_kbps, t.plan_up_kbps, t.burst_down_kbps, t.burst_up_kbps,
	t.burst_seconds, t.down_kbps, t.up_kbps, t.peak_down_kbps, t.peak_up_kbps, t.latency_ms, t.jitter_ms, t.server,
	t.router_peak_down_kbps, t.router_down_kbps, t.router_note, COALESCE(t.samples, '{}'), t.created_at, t.finished_at
	FROM devices_speedtest t LEFT JOIN subscribers_subscriber s ON s.id = t.subscriber_id
	LEFT JOIN packages_package p ON p.id = t.package_id LEFT JOIN routers_router r ON r.id = t.router_id `

// speedWhere is SQL written in this file (a typed constant), never text from a request.
type speedWhere string

const (
	speedByID speedWhere = `WHERE t.isp_id = $1 AND t.id = $2`
	speedList speedWhere = `WHERE t.isp_id = $1 AND t.status <> 'ready' AND ($2::uuid IS NULL OR t.subscriber_id = $2)
		AND ($3::uuid IS NULL OR t.package_id = $3) ORDER BY t.created_at DESC LIMIT 50`
	speedCustomerRun speedWhere = `WHERE t.id = $1 AND t.subscriber_id = ANY($2::uuid[]) AND t.status = 'running'`
	speedOne         speedWhere = `WHERE t.id = $1`
	speedCustomer    speedWhere = `WHERE t.subscriber_id = $1 AND t.status = 'done' ORDER BY t.created_at DESC LIMIT 10`
)

func scanSpeed(row pgx.CollectableRow) (*speedOut, error) {
	o := &speedOut{Plan: map[string]*int{}}
	var subID, fullName, username, pkgID, pkgName *string
	var pd, pu, bd, bu, bs *int
	var created time.Time
	if err := row.Scan(&o.ID, &o.Target, &o.Source, &o.Kind, &o.Login, &o.Status, &subID, &fullName, &username, &pkgID, &pkgName,
		&o.Router, &pd, &pu, &bd, &bu, &bs, &o.Down, &o.Up, &o.PeakDown, &o.PeakUp, &o.Latency, &o.Jitter, &o.Server,
		&o.RPeak, &o.RDown, &o.note, &o.Samples, &created, &o.finished); err != nil {
		return nil, err
	}
	if subID != nil {
		name := deref(fullName)
		if name == "" {
			name = deref(username)
		}
		o.Sub = map[string]string{"id": *subID, "name": name}
	}
	if pkgID != nil {
		o.Pkg = map[string]string{"id": *pkgID, "name": deref(pkgName)}
	}
	o.Plan = map[string]*int{"down_kbps": pd, "up_kbps": pu, "burst_down_kbps": bd, "burst_up_kbps": bu, "burst_seconds": bs}
	o.Created, o.Finished = Time(created), timePtr(o.finished)
	var samples struct {
		Net json.RawMessage `json:"net"`
	}
	_ = json.Unmarshal(o.Samples, &samples)
	o.Network = samples.Net
	if o.Network == nil {
		o.Network = json.RawMessage("null")
	}
	o.Check = o.routerCheck(time.Now())
	return o, nil
}

// routerCheck: one sentence on what the router saw, comparing it with the browser's numbers.
func (o *speedOut) routerCheck(now time.Time) string {
	var net struct {
		On *bool `json:"on"`
	}
	_ = json.Unmarshal(o.Network, &net)
	switch {
	case net.On != nil && !*net.On && o.note != "no_device":
		return "This device wasn't on your network during the test (its internet came from another connection), so " +
			"the numbers are its own internet, not this package. Connect it to your Wi-Fi or line and test again."
	case o.note == "not_connected":
		return o.Login + " wasn't connected on any router during the test, so the device tested wasn't on this connection."
	case o.note == "no_device":
		return "No real router serves this login (only demo routers, or none online), so there was nothing to check " +
			"on a router: the numbers above are this device's own internet."
	case o.note == "no_router":
		return "The package isn't on any online router yet, so the test login couldn't be added."
	case o.RPeak == nil:
		if o.Status == "running" || (o.finished != nil && now.Sub(*o.finished) < 30*time.Second) {
			return "The router check is still running."
		}
		return "Syltech couldn't read this login's speed queue on the router."
	case o.PeakDown != nil && *o.PeakDown != 0 && float64(*o.RPeak) < float64(*o.PeakDown)*0.3:
		return fmt.Sprintf("This device wasn't using %s's login: the router saw at most %.1f Mbps on %s while this device "+
			"got %.1f Mbps, so these numbers aren't this package's. Test on a device signed in as %s.",
			o.Login, float64(*o.RPeak)/1000, o.Login, float64(*o.PeakDown)/1000, o.Login)
	}
	return fmt.Sprintf("The router saw up to %.1f Mbps for %s during the test.", float64(*o.RPeak)/1000, o.Login)
}

func (s *Server) speedTests(ctx context.Context, where speedWhere, args ...any) ([]*speedOut, error) {
	rows, err := s.DB.Query(ctx, speedCols+string(where), args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, scanSpeed)
	if list == nil {
		list = []*speedOut{}
	}
	return list, err
}

func (s *Server) speedTest(ctx context.Context, where speedWhere, args ...any) (*speedOut, error) {
	list, err := s.speedTests(ctx, where, args...)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, notFound("No such test.")
	}
	return list[0], nil
}

// networkCheck: is the device on this ISP's network? Its public IP (as it reaches Syltech) should be one of the
// routers' public IPs (as their tunnels reach Syltech). null when it can't tell (no tunnel addresses yet, or IPv6).
func (s *Server) networkCheck(ctx context.Context, isp, ip string) (map[string]any, error) {
	rows, err := s.DB.Query(ctx, `SELECT wg_endpoint FROM routers_router WHERE isp_id = $1 AND enabled AND wg_endpoint <> ''
		AND connection <> 'demo' LIMIT 500`, isp)
	if err != nil {
		return nil, err
	}
	ends, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	public := map[string]bool{}
	for _, e := range ends {
		host := ""
		if i := strings.LastIndexByte(e, ':'); i >= 0 {
			host = e[:i]
		}
		public[host] = true
	}
	var on any
	digits := ip != "" && strings.Trim(ip, "0123456789.") == "" && strings.Trim(ip, ".") != ""
	if len(public) > 0 && !strings.Contains(ip, ":") && digits {
		on = public[ip]
	}
	return map[string]any{"device_ip": ip, "on": on}, nil
}

// newSpeedTest records a test with the package's promised speeds copied in (old tests still read right after a
// package changes).
func (s *Server) newSpeedTest(ctx context.Context, isp, target, source string, sub, pkg, router, by *string, login, kind,
	status string, samples map[string]any) (int64, error) {
	raw, err := json.Marshal(samples)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.DB.QueryRow(ctx, `INSERT INTO devices_speedtest (isp_id, target, source, subscriber_id, package_id, router_id,
		started_by_id, login, kind, plan_down_kbps, plan_up_kbps, burst_down_kbps, burst_up_kbps, burst_seconds, server,
		router_note, samples, status, created_at)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, b.download_kbps, b.upload_kbps, NULLIF(b.burst_download_kbps, 0),
			NULLIF(b.burst_upload_kbps, 0), NULLIF(b.burst_seconds, 0), '', '', $10, $11, now()
		FROM (SELECT 1) one LEFT JOIN packages_package p ON p.id = $5::uuid LEFT JOIN packages_bandwidth b ON b.id = p.bandwidth_id
		RETURNING id`, isp, target, source, sub, pkg, router, by, login, kind, raw, status).Scan(&id)
	return id, err
}

func (s *Server) startSpeedTest(r *Request) (int, any, error) {
	var in struct {
		Target       *string `json:"target"`
		SubscriberID *string `json:"subscriber_id"`
		PackageID    *string `json:"package_id"`
		BandwidthID  *string `json:"bandwidth_id"`
		Kind         *string `json:"kind"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.Target == nil {
		return 0, nil, invalid("target", "Field required")
	}
	if !(roles{"customer": true, "package": true, "profile": true})[*in.Target] {
		return 0, nil, invalid("target", "Input should be 'customer', 'package' or 'profile'")
	}
	for f, v := range map[string]*string{"subscriber_id": in.SubscriberID, "package_id": in.PackageID, "bandwidth_id": in.BandwidthID} {
		if v != nil && !isUUID(*v) {
			return 0, nil, invalid(f, "Input should be a valid UUID")
		}
		if v != nil {
			*v = strings.ToLower(*v)
		}
	}
	if in.Kind != nil && !sessionKinds[*in.Kind] {
		return 0, nil, invalid("kind", "Input should be 'pppoe' or 'hotspot'")
	}
	t, err := s.tenant(r, speedRoles...)
	if err != nil {
		return 0, nil, err
	}
	if err := r.limit("speedtest", t.ISP.ID, 30, 10*time.Minute); err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	by := &r.User.ID
	var id int64
	password := ""
	if *in.Target == "customer" {
		// a customer's own login is watched on the router straight away
		var username, mac, kind string
		var router, pkg *string
		err := s.DB.QueryRow(ctx, `SELECT username, mac_address, kind, router_id::text, package_id::text FROM subscribers_subscriber
			WHERE isp_id = $1 AND id = $2`, t.ISP.ID, in.SubscriberID).Scan(&username, &mac, &kind, &router, &pkg)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, notFound("No such customer.")
		}
		if err != nil {
			return 0, nil, err
		}
		if username == "" && mac == "" {
			return 0, nil, Fail(400, "no_login", "This customer has no login on the router yet.")
		}
		login := username
		if login == "" {
			login = mac
		}
		net, err := s.networkCheck(ctx, t.ISP.ID, r.ip)
		if err != nil {
			return 0, nil, err
		}
		if id, err = s.newSpeedTest(ctx, t.ISP.ID, "customer", "staff", in.SubscriberID, pkg, router, by, login, kind, "running",
			map[string]any{"net": net}); err != nil {
			return 0, nil, err
		}
		s.later("speed test watch", func(ctx context.Context) error { return s.Routers.WatchSpeedTest(ctx, id) })
	} else {
		// a package (or speed profile, through a package that uses it) gets a test login to sign in with first
		var pkg, kind string
		var err error
		if *in.Target == "package" {
			err = s.DB.QueryRow(ctx, `SELECT id::text, kind FROM packages_package WHERE isp_id = $1 AND id = $2`,
				t.ISP.ID, in.PackageID).Scan(&pkg, &kind)
		} else {
			err = s.DB.QueryRow(ctx, `SELECT id::text, kind FROM packages_package WHERE isp_id = $1 AND bandwidth_id = $2
				AND is_active AND ($3::text IS NULL OR kind = $3) ORDER BY kind, price LIMIT 1`,
				t.ISP.ID, in.BandwidthID, in.Kind).Scan(&pkg, &kind)
			if errors.Is(err, pgx.ErrNoRows) && in.BandwidthID != nil {
				return 0, nil, Fail(400, "no_package", "No package uses this speed profile yet, so there's nothing on the "+
					"routers to test. Add a package with it first.")
			}
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, notFound("No such package.")
		}
		if err != nil {
			return 0, nil, err
		}
		suffix, err := randomFrom("0123456789abcdef", 6)
		if err != nil {
			return 0, nil, err
		}
		login := "speedtest-" + suffix
		if kind == "hotspot" {
			password = login // signs in like any hotspot customer: name = password
		} else if password, err = randomFrom("0123456789", 8); err != nil {
			return 0, nil, err
		}
		if id, err = s.newSpeedTest(ctx, t.ISP.ID, "package", "staff", nil, &pkg, nil, by, login, kind, "ready",
			map[string]any{}); err != nil {
			return 0, nil, err
		}
		pw := password
		s.later("speed test login", func(ctx context.Context) error { return s.Routers.AddTestLogin(ctx, id, pw) })
	}
	o, err := s.speedTest(ctx, speedByID, t.ISP.ID, id)
	if err != nil {
		return 0, nil, err
	}
	var valid any
	if password != "" {
		valid = testLoginFor
	}
	return 200, struct {
		*speedOut
		Password string `json:"password"`
		Valid    any    `json:"valid_minutes"`
	}{o, password, valid}, nil
}

func speedID(r *Request) (int64, error) {
	var id int64
	if _, err := fmt.Sscan(r.PathValue("id"), &id); err != nil || fmt.Sprint(id) != r.PathValue("id") {
		return 0, invalid("path.test_id", "Input should be a valid integer, unable to parse string as an integer")
	}
	return id, nil
}

// runSpeedTest: a package tester has signed in with the test login; watch it on the router while the browser tests.
func (s *Server) runSpeedTest(r *Request) (int, any, error) {
	id, err := speedID(r)
	if err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r, speedRoles...)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	net, err := s.networkCheck(ctx, t.ISP.ID, r.ip)
	if err != nil {
		return 0, nil, err
	}
	raw, _ := json.Marshal(map[string]any{"net": net})
	tag, err := s.DB.Exec(ctx, `UPDATE devices_speedtest SET status = 'running', router_note = '',
		samples = COALESCE(samples, '{}') || $3 WHERE isp_id = $1 AND id = $2`, t.ISP.ID, id, raw)
	if err != nil {
		return 0, nil, err
	}
	if tag.RowsAffected() == 0 {
		return 0, nil, notFound("No such test.")
	}
	s.later("speed test watch", func(ctx context.Context) error { return s.Routers.WatchSpeedTest(ctx, id) })
	o, err := s.speedTest(ctx, speedByID, t.ISP.ID, id)
	return 200, o, err
}

// speedResult reads what the browser measured.
type speedResult struct {
	Down, Up, PeakDown, PeakUp, Latency, Jitter int
	Server                                      string
	DownSamples, UpSamples                      []int
}

func readSpeedResult(r *Request) (*speedResult, error) {
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, invalid("non_field", "Send valid JSON.")
	}
	out := &speedResult{}
	// every field's problem at once, as the form reads them
	fields, first := map[string]string{}, ""
	bad := func(err error) {
		var e *Error
		if errors.As(err, &e) {
			for k, v := range e.Details["fields"].(map[string]string) {
				fields[k] = v
				if first == "" {
					first = v
				}
			}
		}
	}
	whole := func(field string, v json.RawMessage, hi int) (int, error) {
		var f float64
		if json.Unmarshal(v, &f) != nil {
			return 0, invalid(field, "Input should be a valid integer")
		}
		if f != math.Trunc(f) {
			return 0, invalid(field, "Input should be a valid integer, got a number with a fractional part")
		}
		if f < 0 {
			return 0, invalid(field, "Input should be greater than or equal to 0")
		}
		if f > float64(hi) {
			return 0, invalid(field, fmt.Sprintf("Input should be less than or equal to %d", hi))
		}
		return int(f), nil
	}
	for _, f := range []struct {
		name string
		to   *int
		hi   int
	}{{"down_kbps", &out.Down, 10_000_000}, {"up_kbps", &out.Up, 10_000_000}, {"peak_down_kbps", &out.PeakDown, 10_000_000},
		{"peak_up_kbps", &out.PeakUp, 10_000_000}, {"latency_ms", &out.Latency, 60_000}, {"jitter_ms", &out.Jitter, 60_000}} {
		v, ok := raw[f.name]
		if !ok || string(v) == "null" {
			bad(invalid(f.name, "Field required"))
			continue
		}
		n, err := whole(f.name, v, f.hi)
		if err != nil {
			bad(err)
			continue
		}
		*f.to = n
	}
	if v, ok := raw["server"]; ok {
		if json.Unmarshal(v, &out.Server) != nil {
			bad(invalid("server", "Input should be a valid string"))
		} else if len([]rune(out.Server)) > 60 {
			bad(invalid("server", "String should have at most 60 characters"))
		}
	}
	for name, to := range map[string]*[]int{"down_samples": &out.DownSamples, "up_samples": &out.UpSamples} {
		v, ok := raw[name]
		if !ok {
			continue
		}
		var list []json.RawMessage
		if json.Unmarshal(v, &list) != nil || list == nil {
			bad(invalid(name, "Input should be a valid list"))
			continue
		}
		if len(list) > 120 {
			bad(invalid(name, "List should have at most 120 items after validation"))
			continue
		}
		for _, x := range list {
			var f float64
			if json.Unmarshal(x, &f) != nil || f != math.Trunc(f) || math.Abs(f) > math.MaxInt32 {
				bad(invalid(name, "Input should be a valid integer"))
				break
			}
			*to = append(*to, int(f))
		}
	}
	if len(fields) > 0 {
		return nil, Fail(422, "validation_error", first).With(map[string]any{"fields": fields})
	}
	return out, nil
}

// finishSpeedTest stores the browser's numbers next to what the router saw (the watcher may still be writing its
// half into samples: the merge happens in the UPDATE, so neither side's write is lost).
func (s *Server) finishSpeedTest(ctx context.Context, id int64, in *speedResult) error {
	down, up := in.DownSamples, in.UpSamples
	if down == nil {
		down = []int{}
	}
	if up == nil {
		up = []int{}
	}
	raw, err := json.Marshal(map[string][]int{"down": down[:min(len(down), 60)], "up": up[:min(len(up), 60)]})
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `UPDATE devices_speedtest SET down_kbps = $2, up_kbps = $3, peak_down_kbps = $4, peak_up_kbps = $5,
		latency_ms = $6, jitter_ms = $7, server = $8, samples = COALESCE(samples, '{}') || $9, status = 'done', finished_at = now()
		WHERE id = $1`, id, in.Down, in.Up, in.PeakDown, in.PeakUp, in.Latency, in.Jitter, in.Server, raw)
	return err
}

func (s *Server) speedTestResult(r *Request) (int, any, error) {
	id, err := speedID(r)
	if err != nil {
		return 0, nil, err
	}
	in, err := readSpeedResult(r)
	if err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r, speedRoles...)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	if _, err := s.speedTest(ctx, speedByID, t.ISP.ID, id); err != nil {
		return 0, nil, err
	}
	if err := s.finishSpeedTest(ctx, id, in); err != nil {
		return 0, nil, err
	}
	o, err := s.speedTest(ctx, speedByID, t.ISP.ID, id)
	return 200, o, err
}

func (s *Server) listSpeedTests(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	var sub, pkg *string
	for name, to := range map[string]**string{"subscriber": &sub, "package": &pkg} {
		if v := r.URL.Query().Get(name); v != "" {
			if !isUUID(v) {
				return 0, nil, invalid(name, "Input should be a valid UUID")
			}
			v = strings.ToLower(v)
			*to = &v
		}
	}
	list, err := s.speedTests(r.Context(), speedList, t.ISP.ID, sub, pkg)
	return 200, map[string]any{"items": list}, err
}

func (s *Server) getSpeedTest(r *Request) (int, any, error) {
	id, err := speedID(r)
	if err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	o, err := s.speedTest(r.Context(), speedByID, t.ISP.ID, id)
	return 200, o, err
}

// ---- the customer's own speed test (their account page) ------------------------------------------------------------

func (s *Server) custSpeedTest(r *Request) (int, any, error) {
	cs, err := s.customer(r)
	if err != nil {
		return 0, nil, err
	}
	sub, err := s.custSubFromPath(r, cs)
	if err != nil {
		return 0, nil, err
	}
	if err := r.limit("cust-speedtest", sub.ID, 6, 10*time.Minute); err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	login := sub.Username
	if login == "" {
		login = sub.MAC
	}
	var pkg *string
	if sub.Pkg != nil {
		pkg = &sub.Pkg.ID
	}
	net, err := s.networkCheck(ctx, sub.ISP, r.ip)
	if err != nil {
		return 0, nil, err
	}
	id, err := s.newSpeedTest(ctx, sub.ISP, "customer", "customer", &sub.ID, pkg, sub.Router, nil, login, sub.Kind, "running",
		map[string]any{"net": net})
	if err != nil {
		return 0, nil, err
	}
	if login != "" {
		s.later("speed test watch", func(ctx context.Context) error { return s.Routers.WatchSpeedTest(ctx, id) })
	}
	o, err := s.speedTest(ctx, speedByID, sub.ISP, id)
	return 200, o, err
}

func (s *Server) custSpeedResult(r *Request) (int, any, error) {
	id, err := speedID(r)
	if err != nil {
		return 0, nil, err
	}
	in, err := readSpeedResult(r)
	if err != nil {
		return 0, nil, err
	}
	cs, err := s.customer(r)
	if err != nil {
		return 0, nil, err
	}
	ids := make([]string, len(cs.subs))
	for i, x := range cs.subs {
		ids[i] = x.ID
	}
	ctx := r.Context()
	o, err := s.speedTest(ctx, speedCustomerRun, id, ids)
	if err != nil {
		return 0, nil, err
	}
	if err := s.finishSpeedTest(ctx, id, in); err != nil {
		return 0, nil, err
	}
	list, err := s.speedTests(ctx, speedOne, o.ID)
	if err != nil || len(list) == 0 {
		return 0, nil, err
	}
	return 200, list[0], nil
}

func (s *Server) custSpeedTests(r *Request) (int, any, error) {
	cs, err := s.customer(r)
	if err != nil {
		return 0, nil, err
	}
	sub, err := s.custSubFromPath(r, cs)
	if err != nil {
		return 0, nil, err
	}
	list, err := s.speedTests(r.Context(), speedCustomer, sub.ID)
	return 200, map[string]any{"items": list}, err
}
