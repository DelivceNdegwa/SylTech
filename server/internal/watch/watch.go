// Package watch is syld watching itself and the server it runs on, with nothing else installed: a sample every
// 15 seconds from the kernel's own files (/proc, cgroup) and Go's runtime, the last hour kept in memory, one row a
// minute in Postgres for 30 days, every crash recorded with its stack, and the API's endpoints timed. The Health
// page in the console reads it; alerts.go emails Syltech's staff when something needs a person.
//
// Inside a container /proc/stat, /proc/meminfo and the root file system report the whole server (Docker doesn't
// hide them), which is what we want: the server's CPU, memory and disk, plus syld's own share.
package watch

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Every is how often a sample is taken; the hour in memory is 240 of them.
const (
	Every    = 15 * time.Second
	hourSize = int(time.Hour / Every)
	keepLast = 30 // slow and failed calls shown on the Health page
)

// Sample is one look at the server and at syld.
type Sample struct {
	At         time.Time `json:"at"`
	CPU        float64   `json:"cpu"` // server CPU busy, % (since the sample before)
	MemUsed    uint64    `json:"mem_used"`
	MemTotal   uint64    `json:"mem_total"`
	SwapUsed   uint64    `json:"swap_used"`
	DiskUsed   uint64    `json:"disk_used"`
	DiskTotal  uint64    `json:"disk_total"`
	Load1      float64   `json:"load1"`
	SyldMem    uint64    `json:"syld_mem"`   // resident memory
	SyldLimit  uint64    `json:"syld_limit"` // the container's memory limit (0: none)
	Heap       uint64    `json:"heap"`       // Go heap in use
	Goroutines int       `json:"goroutines"`
	DBConns    int32     `json:"db_conns"`
	DBOK       bool      `json:"db_ok"`
	DBMillis   float64   `json:"db_ms"` // a round trip to Postgres
}

// Call is one slow or failed API call (no query strings or bodies: nothing personal).
type Call struct {
	At      time.Time `json:"at"`
	Route   string    `json:"route"`
	Status  int       `json:"status"`
	Millis  float64   `json:"ms"`
	Message string    `json:"message,omitempty"`
}

// Since: how long this syld has been running (zero before Start).
func (w *Watch) Since() time.Duration {
	if w == nil || w.started.IsZero() {
		return 0
	}
	return time.Since(w.started)
}

// Endpoint is an API route's record since syld started.
type Endpoint struct {
	Route  string  `json:"route"`
	Calls  int64   `json:"calls"`
	Errors int64   `json:"errors"` // 5xx
	Slow   int64   `json:"slow"`   // over a second
	Total  float64 `json:"total_ms"`
	Max    float64 `json:"max_ms"`
}

// Watch holds the samples and counters. Its methods are safe from any goroutine.
type Watch struct {
	DB        *pgxpool.Pool
	Version   string
	CrashFile string // where the Go runtime writes a fatal crash; read back at the next start
	Root      string // the file system to measure ("/")

	mu       sync.Mutex
	started  time.Time
	run      int64
	hour     []Sample
	prevCPU  [2]uint64 // busy, total
	minute   struct{ requests, errors, slow int }
	flushed  time.Time
	eps      map[string]*Endpoint
	slow     []Call
	fails    []Call
	dbFailed int // pings failed in a row
}

// Start records this run, and a crash if the last one never said goodbye, then sends fatal crash output to the
// crash file for next time. Call Stop on a clean exit.
func (w *Watch) Start(ctx context.Context) {
	w.mu.Lock()
	w.started = time.Now()
	w.eps = map[string]*Endpoint{}
	if w.Root == "" {
		w.Root = "/"
	}
	w.mu.Unlock()

	fatal := ""
	if w.CrashFile != "" {
		if b, err := os.ReadFile(w.CrashFile); err == nil && len(b) > 0 {
			fatal = string(b)
		}
		if f, err := os.OpenFile(w.CrashFile, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600); err == nil {
			if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
				slog.Warn("watch: crash output", "err", err)
			}
			_ = f.Close() // SetCrashOutput keeps its own copy
		}
	}

	var last *time.Time
	var lastID int64
	err := w.DB.QueryRow(ctx, `SELECT id, started_at FROM syld_runs WHERE stopped_at IS NULL ORDER BY id DESC LIMIT 1`).Scan(&lastID, &last)
	if err == nil && last != nil {
		_, _ = w.DB.Exec(ctx, `UPDATE syld_runs SET stopped_at = now() WHERE stopped_at IS NULL`)
		started := last.In(time.FixedZone("EAT", 3*3600)).Format("2 Jan 15:04")
		msg := "syld stopped without shutting down (the run started " + started + "): a crash, running out of memory, " +
			"or the server restarting suddenly."
		place := ""
		if fatal != "" {
			msg = "syld crashed (the run started " + started + "): " + firstLine(fatal)
			place = "runtime"
		}
		w.record(ctx, "stopped", place, msg, cut(fatal, 64<<10), time.Now())
	}
	if err := w.DB.QueryRow(ctx, `INSERT INTO syld_runs (version) VALUES ($1) RETURNING id`, cut(w.Version, 64)).Scan(&w.run); err != nil {
		slog.Warn("watch: recording this run", "err", err)
	}
}

// Stop marks this run as ended cleanly.
func (w *Watch) Stop() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if w.run != 0 {
		if _, err := w.DB.Exec(ctx, `UPDATE syld_runs SET stopped_at = now() WHERE id = $1`, w.run); err != nil {
			slog.Warn("watch: couldn't mark this run stopped (the next start will count it as a crash)", "err", err)
		}
	}
}

// Crash records a recovered panic (a request or a job); syld carries on.
func (w *Watch) Crash(kind, place string, p any, stack []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	w.record(ctx, kind, place, fmt.Sprint(p), cut(string(stack), 64<<10), time.Now())
}

func (w *Watch) record(ctx context.Context, kind, place, msg, stack string, at time.Time) {
	if _, err := w.DB.Exec(ctx, `INSERT INTO syld_crashes (at, kind, place, message, stack) VALUES ($1, $2, $3, $4, $5)`,
		at, kind, cut(place, 200), cut(msg, 2000), stack); err != nil {
		slog.Error("watch: recording a crash", "err", err, "kind", kind, "place", place)
	}
}

// Request counts one API call. route is the pattern ("GET /api/v1/routers/{id}"), never the actual path.
func (w *Watch) Request(route string, status int, took time.Duration, failure string) {
	ms := float64(took.Microseconds()) / 1000
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.eps == nil {
		w.eps = map[string]*Endpoint{}
	}
	e := w.eps[route]
	if e == nil {
		e = &Endpoint{Route: route}
		w.eps[route] = e
	}
	e.Calls++
	e.Total += ms
	if ms > e.Max {
		e.Max = ms
	}
	w.minute.requests++
	c := Call{At: time.Now(), Route: route, Status: status, Millis: ms}
	if status >= 500 {
		e.Errors++
		w.minute.errors++
		c.Message = cut(failure, 300)
		w.fails = keep(w.fails, c)
	}
	if took > time.Second && !long(route) {
		e.Slow++
		w.minute.slow++
		w.slow = keep(w.slow, c)
	}
}

// long: routes that are slow on purpose (they wait on a router or stream a file), so not counted as slow.
func long(route string) bool {
	for _, s := range []string{"/export", "/speed-test", "/listen", "/events"} {
		if strings.Contains(route, s) {
			return true
		}
	}
	return false
}

func keep(list []Call, c Call) []Call {
	list = append(list, c)
	if len(list) > keepLast {
		list = list[len(list)-keepLast:]
	}
	return list
}

// Sample takes a sample now (every 15 seconds), and once a minute writes the minute to Postgres.
func (w *Watch) Sample(ctx context.Context) error {
	s := Sample{At: time.Now().UTC(), Goroutines: runtime.NumGoroutine()}
	busy, total := readCPU()
	s.MemTotal, s.MemUsed, s.SwapUsed = readMem()
	s.DiskTotal, s.DiskUsed = disk(w.Root)
	s.Load1 = readLoad()
	s.SyldMem = readRSS()
	s.SyldLimit = cgroupLimit()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	s.Heap = ms.HeapInuse
	s.DBConns = w.DB.Stat().TotalConns()
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	t0 := time.Now()
	s.DBOK = w.DB.Ping(pctx) == nil
	s.DBMillis = float64(time.Since(t0).Microseconds()) / 1000
	cancel()

	w.mu.Lock()
	if w.prevCPU[1] != 0 && total > w.prevCPU[1] {
		s.CPU = round1(100 * float64(busy-w.prevCPU[0]) / float64(total-w.prevCPU[1]))
	}
	w.prevCPU = [2]uint64{busy, total}
	if s.DBOK {
		w.dbFailed = 0
	} else {
		w.dbFailed++
	}
	w.hour = append(w.hour, s)
	if len(w.hour) > hourSize {
		w.hour = w.hour[len(w.hour)-hourSize:]
	}
	due := s.At.Truncate(time.Minute).After(w.flushed) && !w.flushed.IsZero()
	if w.flushed.IsZero() {
		w.flushed = s.At.Truncate(time.Minute)
	}
	var row []any
	if due {
		row = w.minuteRow(s.At.Truncate(time.Minute))
		w.flushed = s.At.Truncate(time.Minute)
	}
	w.mu.Unlock()

	if row != nil && s.DBOK {
		_, err := w.DB.Exec(ctx, `INSERT INTO syld_metrics (at, cpu, mem_used, mem_total, disk_used, disk_total, syld_mem,
			goroutines, db_conns, requests, errors, slow) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT (at) DO NOTHING`, row...)
		return err
	}
	return nil
}

// minuteRow sums up the minute that just ended (the caller holds mu): CPU averaged, memory and disk at their most.
func (w *Watch) minuteRow(end time.Time) []any {
	start := end.Add(-time.Minute)
	var cpu float64
	var n int
	var memUsed, memTotal, diskUsed, diskTotal, syld uint64
	var gor int
	var conns int32
	for _, s := range w.hour {
		if s.At.Before(start) || !s.At.Before(end) {
			continue
		}
		n++
		cpu += s.CPU
		memUsed, memTotal = max(memUsed, s.MemUsed), s.MemTotal
		diskUsed, diskTotal = max(diskUsed, s.DiskUsed), s.DiskTotal
		syld, gor, conns = max(syld, s.SyldMem), max(gor, s.Goroutines), max(conns, s.DBConns)
	}
	if n == 0 {
		return nil
	}
	m := w.minute
	w.minute.requests, w.minute.errors, w.minute.slow = 0, 0, 0
	return []any{start, round1(cpu / float64(n)), int64(memUsed), int64(memTotal), int64(diskUsed), int64(diskTotal),
		int64(syld), gor, conns, m.requests, m.errors, m.slow}
}

// Prune keeps 30 days of minutes and 90 days of runs, crashes and alerts (run daily).
func (w *Watch) Prune(ctx context.Context) error {
	for _, q := range []string{
		`DELETE FROM syld_metrics WHERE at < now() - interval '30 days'`,
		`DELETE FROM syld_runs WHERE started_at < now() - interval '90 days'`,
		`DELETE FROM syld_crashes WHERE at < now() - interval '90 days'`,
		`DELETE FROM syld_alerts WHERE resolved_at < now() - interval '90 days'`,
	} {
		if _, err := w.DB.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// Snapshot is what the Health page shows from memory.
type Snapshot struct {
	Now       *Sample    `json:"now"`
	Hour      []Sample   `json:"hour"`
	Started   time.Time  `json:"started_at"`
	Version   string     `json:"version"`
	CPUs      int        `json:"cpus"`
	GoVersion string     `json:"go_version"`
	Endpoints []Endpoint `json:"endpoints"`
	Slow      []Call     `json:"slow"`
	Failed    []Call     `json:"failed"`
}

// Snapshot copies the current picture. Endpoints come busiest first (by total time), at most 25.
func (w *Watch) Snapshot() Snapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := Snapshot{Hour: append([]Sample(nil), w.hour...), Started: w.started, Version: w.Version, CPUs: runtime.NumCPU(),
		GoVersion: runtime.Version(), Slow: reversed(w.slow), Failed: reversed(w.fails), Endpoints: []Endpoint{}}
	if n := len(w.hour); n > 0 {
		last := w.hour[n-1]
		out.Now = &last
	}
	for _, e := range w.eps {
		out.Endpoints = append(out.Endpoints, *e)
	}
	sort.Slice(out.Endpoints, func(i, j int) bool { return out.Endpoints[i].Total > out.Endpoints[j].Total })
	if len(out.Endpoints) > 25 {
		out.Endpoints = out.Endpoints[:25]
	}
	return out
}

func reversed(c []Call) []Call {
	out := make([]Call, 0, len(c))
	for i := len(c) - 1; i >= 0; i-- {
		out = append(out, c[i])
	}
	return out
}

// recent returns the last n samples (the caller holds mu).
func (w *Watch) recent(n int) []Sample {
	if len(w.hour) < n {
		return w.hour
	}
	return w.hour[len(w.hour)-n:]
}

// ---- reading the kernel's files -----------------------------------------------------------------------------

var procRoot = "/proc" // tests point it at testdata

// readCPU: the server's busy and total CPU time since boot (/proc/stat's first line).
func readCPU() (busy, total uint64) {
	b, err := os.ReadFile(procRoot + "/stat")
	if err != nil {
		return 0, 0
	}
	line, _, _ := strings.Cut(string(b), "\n")
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return 0, 0
	}
	var idle uint64
	for i, v := range f[1:] {
		if i >= 8 { // guest time is already counted in user
			break
		}
		n, _ := strconv.ParseUint(v, 10, 64)
		total += n
		if i == 3 || i == 4 { // idle, iowait
			idle += n
		}
	}
	return total - idle, total
}

// readMem: the server's memory and what's in use (total minus what's available, as `free` shows it), and swap in use.
func readMem() (total, used, swap uint64) {
	b, err := os.ReadFile(procRoot + "/meminfo")
	if err != nil {
		return 0, 0, 0
	}
	v := map[string]uint64{}
	for _, line := range strings.Split(string(b), "\n") {
		k, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) > 0 {
			n, _ := strconv.ParseUint(f[0], 10, 64)
			v[k] = n * 1024
		}
	}
	total = v["MemTotal"]
	if a, ok := v["MemAvailable"]; ok && a <= total {
		used = total - a
	}
	if v["SwapFree"] <= v["SwapTotal"] {
		swap = v["SwapTotal"] - v["SwapFree"]
	}
	return total, used, swap
}

func readLoad() float64 {
	b, err := os.ReadFile(procRoot + "/loadavg")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	n, _ := strconv.ParseFloat(f[0], 64)
	return n
}

// readRSS: syld's resident memory.
func readRSS() uint64 {
	b, err := os.ReadFile(procRoot + "/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				n, _ := strconv.ParseUint(f[1], 10, 64)
				return n * 1024
			}
		}
	}
	return 0
}

// cgroupLimit: the container's memory limit (cgroup v2), 0 when there is none.
func cgroupLimit() uint64 {
	b, err := os.ReadFile("/sys/fs/cgroup/memory.max")
	if err != nil {
		return 0
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil { // "max"
		return 0
	}
	return n
}

// disk: the size of the file system holding root and what's used, as `df` counts it (reserved blocks excluded).
func disk(root string) (total, used uint64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(root, &st); err != nil {
		return 0, 0
	}
	bs := uint64(st.Bsize)
	used = (st.Blocks - st.Bfree) * bs
	return used + st.Bavail*bs, used
}

// ---- small helpers -------------------------------------------------------------------------------------------

func round1(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }

func pct(part, whole uint64) float64 {
	if whole == 0 {
		return 0
	}
	return 100 * float64(part) / float64(whole)
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n]
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	line, _, _ := strings.Cut(s, "\n")
	return cut(line, 300)
}
