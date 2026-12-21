package watch

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// Alert thresholds. An alert opens once and closes once ("resolved"), so a problem sends two emails, not hundreds;
// the closing threshold sits below the opening one so a value hovering at the line doesn't flap.
const (
	memOpen, memClose   = 85.0, 80.0 // server memory in use, % (for a minute)
	diskOpen, diskClose = 85.0, 80.0 // disk used, %
	cpuOpen, cpuClose   = 90.0, 70.0 // CPU busy, % (averaged over 5 minutes)
	syldOpen, syldClose = 85.0, 70.0 // syld's memory against its container limit, %
	crashGap            = 10 * time.Minute
)

// Sender delivers an alert to the people who look after Syltech (email; nil only in tests).
type Sender func(ctx context.Context, to []string, subject, title string, lines []string) error

// Alerts checks the samples and the routers and tells staff when something needs a person.
type Alerts struct {
	W     *Watch
	Send  Sender
	Extra []string // SYLD_ALERT_EMAILS: addresses beyond the console's super admins and tech staff
	Site  string   // link to the Health page

	mu        sync.Mutex
	open      map[string]*open
	loaded    bool
	lastCrash int64
	crashSent time.Time
	online    []int // routers online, one count a minute, last 6
	routerAt  time.Time
	people    []string
	peopleAt  time.Time
}

type open struct {
	id     int64
	title  string
	opened time.Time
	peak   int // routers: how many were online before the drop
}

// Check runs every 30 seconds.
func (a *Alerts) Check(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loaded {
		a.load(ctx)
	}
	w := a.W
	w.mu.Lock()
	last := w.recent(1)
	minute := append([]Sample(nil), w.recent(4)...)
	five := append([]Sample(nil), w.recent(20)...)
	dbDown := w.dbFailed >= 2
	w.mu.Unlock()
	if len(last) == 0 {
		return nil
	}
	s := last[0]

	a.judge(ctx, "database", dbDown, !dbDown, "Postgres isn't answering",
		"syld can't reach the database, so the dashboard and payments are failing. Docker restarts Postgres if it stopped; if this doesn't clear in a few minutes, check the server.")
	if !dbDown {
		a.crashes(ctx)
		a.routers(ctx)
	}

	memHigh, memLow := len(minute) == 4, true
	for _, m := range minute {
		p := pct(m.MemUsed, m.MemTotal)
		memHigh = memHigh && p > memOpen
		memLow = memLow && p < memClose
	}
	a.judge(ctx, "memory", memHigh, memLow, "Server memory is almost full",
		fmt.Sprintf("%.0f%% of the server's memory is in use (%s of %s). Above about 95%% the server starts swapping and slows down.",
			pct(s.MemUsed, s.MemTotal), size(s.MemUsed), size(s.MemTotal)))

	dp := pct(s.DiskUsed, s.DiskTotal)
	a.judge(ctx, "disk", dp > diskOpen, dp < diskClose, "The server's disk is almost full",
		fmt.Sprintf("%.0f%% of the disk is used (%s of %s). A full disk stops Postgres from saving anything.", dp, size(s.DiskUsed), size(s.DiskTotal)))

	var cpu float64
	for _, m := range five {
		cpu += m.CPU
	}
	if len(five) > 0 {
		cpu /= float64(len(five))
	}
	a.judge(ctx, "cpu", len(five) == 20 && cpu > cpuOpen, cpu < cpuClose, "The server's CPU has been flat out for 5 minutes",
		fmt.Sprintf("CPU averaged %.0f%% over the last 5 minutes. Pages and payments will be slow until it eases.", cpu))

	if s.SyldLimit > 0 {
		sp := pct(s.SyldMem, s.SyldLimit)
		a.judge(ctx, "syld_memory", sp > syldOpen, sp < syldClose, "syld is close to its memory limit",
			fmt.Sprintf("syld uses %s of the %s it's allowed. At the limit Docker restarts it (a few seconds of errors).", size(s.SyldMem), size(s.SyldLimit)))
	}
	return nil
}

// judge opens an alert when bad and none is open, closes it when good.
func (a *Alerts) judge(ctx context.Context, kind string, bad, good bool, title, detail string) {
	o := a.open[kind]
	switch {
	case bad && o == nil:
		o = &open{title: title, opened: time.Now()}
		_ = a.W.DB.QueryRow(ctx, `INSERT INTO syld_alerts (kind, title, detail) VALUES ($1, $2, $3)
			ON CONFLICT (kind) WHERE resolved_at IS NULL DO NOTHING RETURNING id`, kind, title, cut(detail, 1000)).Scan(&o.id)
		a.open[kind] = o
		a.notify(ctx, title, []string{detail})
	case good && o != nil:
		delete(a.open, kind)
		if o.id != 0 {
			_, _ = a.W.DB.Exec(ctx, `UPDATE syld_alerts SET resolved_at = now() WHERE id = $1`, o.id)
		} else { // opened while the database was down: write it down now, opened and resolved
			_, _ = a.W.DB.Exec(ctx, `INSERT INTO syld_alerts (kind, title, detail, opened_at, resolved_at) VALUES ($1, $2, $3, $4, now())`,
				kind, o.title, "", o.opened)
		}
		a.notify(ctx, "Resolved: "+o.title, []string{fmt.Sprintf("Back to normal after %s.", since(o.opened))})
	}
}

// crashes: one email for any crashes since the last check, at most every 10 minutes (a crash loop is one email).
func (a *Alerts) crashes(ctx context.Context) {
	var n int
	var newest int64
	var place, msg string
	err := a.W.DB.QueryRow(ctx, `SELECT count(*), COALESCE(max(id), 0),
			COALESCE((SELECT place FROM syld_crashes WHERE id > $1 ORDER BY id DESC LIMIT 1), ''),
			COALESCE((SELECT message FROM syld_crashes WHERE id > $1 ORDER BY id DESC LIMIT 1), '')
		FROM syld_crashes WHERE id > $1`, a.lastCrash).Scan(&n, &newest, &place, &msg)
	if err != nil || n == 0 || time.Since(a.crashSent) < crashGap {
		return
	}
	a.lastCrash, a.crashSent = newest, time.Now()
	title := "syld crashed"
	if n > 1 {
		title = fmt.Sprintf("syld crashed %d times", n)
	}
	where := ""
	if place != "" {
		where = " (" + place + ")"
	}
	lines := []string{"Latest" + where + ": " + cut(msg, 300), "syld carried on or was restarted by Docker. The stack trace is on the Health page."}
	_, _ = a.W.DB.Exec(ctx, `INSERT INTO syld_alerts (kind, title, detail, resolved_at) VALUES ('crash', $1, $2, now())`, title, cut(strings.Join(lines, " "), 1000))
	a.notify(ctx, title, lines)
}

// routers: half or more of the real routers that were online going offline within 5 minutes is the hub or the
// network, not one ISP's power cut. Needs at least 3 online to mean anything.
func (a *Alerts) routers(ctx context.Context) {
	if a.minuteOld() {
		return
	}
	var now int
	if err := a.W.DB.QueryRow(ctx, `SELECT count(*) FROM routers_router WHERE status = 'online' AND connection <> 'demo'`).Scan(&now); err != nil {
		return
	}
	a.online = append(a.online, now)
	if len(a.online) > 6 {
		a.online = a.online[len(a.online)-6:]
	}
	peak := 0
	for _, n := range a.online {
		peak = max(peak, n)
	}
	o := a.open["routers"]
	if o == nil && peak >= 3 && now*2 <= peak {
		a.judge(ctx, "routers", true, false, "Routers dropped offline together",
			fmt.Sprintf("%d of %d routers went offline within 5 minutes. When many ISPs drop at once it's usually the tunnel hub or the server's network, not the routers.", peak-now, peak))
		if o = a.open["routers"]; o != nil {
			o.peak = peak
		}
		return
	}
	if o != nil && now*10 >= o.peak*8 {
		a.judge(ctx, "routers", false, true, o.title, "")
	}
}

// minuteOld: the router count is taken once a minute, not on every 30-second check.
func (a *Alerts) minuteOld() bool {
	if time.Since(a.routerAt) < 55*time.Second {
		return true
	}
	a.routerAt = time.Now()
	return false
}

// load picks up alerts still open from before a restart, so they aren't sent again.
func (a *Alerts) load(ctx context.Context) {
	a.open = map[string]*open{}
	rows, err := a.W.DB.Query(ctx, `SELECT id, kind, title, opened_at FROM syld_alerts WHERE resolved_at IS NULL`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var o open
		var kind string
		if rows.Scan(&o.id, &kind, &o.title, &o.opened) == nil {
			a.open[kind] = &o
		}
	}
	_ = a.W.DB.QueryRow(ctx, `SELECT COALESCE(max(id), 0) FROM syld_crashes WHERE at < now() - interval '1 minute'`).Scan(&a.lastCrash)
	a.loaded = true
}

// notify emails the super admins and tech staff (their list is refreshed every 10 minutes and kept for when the
// database is the problem), plus SYLD_ALERT_EMAILS.
func (a *Alerts) notify(ctx context.Context, title string, lines []string) {
	slog.Warn("alert", "title", title, "detail", strings.Join(lines, " "))
	if a.Send == nil {
		return
	}
	if time.Since(a.peopleAt) > 10*time.Minute {
		if people, err := a.staff(ctx); err == nil {
			a.people, a.peopleAt = people, time.Now()
		}
	}
	to := unique(append(append([]string(nil), a.people...), a.Extra...))
	if len(to) == 0 {
		slog.Warn("alert not emailed: no super admin or tech staff with an email, and no SYLD_ALERT_EMAILS")
		return
	}
	if a.Site != "" {
		lines = append(lines, "Health page: "+strings.TrimRight(a.Site, "/")+"/platform/health")
	}
	if err := a.Send(ctx, to, "Syltech: "+title, title, lines); err != nil {
		slog.Error("alert email failed", "err", err)
	}
}

func (a *Alerts) staff(ctx context.Context) ([]string, error) {
	rows, err := a.W.DB.Query(ctx, `SELECT email FROM accounts_user WHERE is_active AND is_platform_admin AND NOT is_superuser
		AND platform_role IN ('super_admin', 'tech') AND email <> '' ORDER BY email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if rows.Scan(&e) == nil {
			out = append(out, e)
		}
	}
	return out, rows.Err()
}

func unique(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range list {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" && strings.Contains(s, "@") && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func since(t time.Time) string {
	d := time.Since(t).Round(time.Minute)
	if d < time.Minute {
		return "under a minute"
	}
	if d < time.Hour {
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	}
	return fmt.Sprintf("%.1f hours", d.Hours())
}

// size: bytes for people (MB under a GB, else GB with one decimal).
func size(b uint64) string {
	if b < 1<<30 {
		return fmt.Sprintf("%d MB", b>>20)
	}
	return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
}
