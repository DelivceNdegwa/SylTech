package live

import (
	"context"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Believable live readings for demo routers (connection "demo": no device behind them), built from the customers
// Syltech has on that router so the same rules and screens run. Stable per customer (seeded by their id), so the
// same few people have weak Wi-Fi or keep reconnecting from one minute to the next, the way real problems persist.

var hosts = []string{"Galaxy-A14", "TECNO-SPARK-10", "iPhone", "Infinix-HOT-30", "itel-A70", "Redmi-Note-12", "HUAWEI-Y9",
	"OPPO-A17", "android-3f2a9c", "DESKTOP-K4H2", "Galaxy-A05s", "TECNO-CAMON-20", "vivo-Y16", "iPad",
	"Nokia-G21", "Smart-TV", "HP-LAPTOP", "realme-C55"}

func seeded(id string) *rand.Rand {
	h := fnv.New64a()
	h.Write([]byte(id))
	return rand.New(rand.NewPCG(h.Sum64(), 0x5ec7))
}

func between(r *rand.Rand, lo, hi int) int { return lo + r.IntN(hi-lo+1) }

func (c *Collector) demo(ctx context.Context, rt routerRow) (Readings, error) {
	now := time.Now()
	minute := int(now.Unix() / 60)
	// hotspot buyers aren't tied to one router: spread the unassigned ones across the ISP's demo routers
	var peers []string
	q, err := c.DB.Query(ctx, `SELECT id::text FROM routers_router WHERE isp_id = $1 AND connection = 'demo'`, rt.isp)
	if err != nil {
		return Readings{}, err
	}
	for q.Next() {
		var id string
		if q.Scan(&id) == nil {
			peers = append(peers, id)
		}
	}
	q.Close()
	sort.Strings(peers)
	mine := 0
	for i, p := range peers {
		if p == rt.id {
			mine = i
		}
	}
	q, err = c.DB.Query(ctx, `SELECT s.id::text, s.kind, s.username, s.mac_address, s.router_id IS NOT NULL, b.download_kbps
		FROM subscribers_subscriber s JOIN packages_package p ON p.id = s.package_id JOIN packages_bandwidth b ON b.id = p.bandwidth_id
		WHERE (s.router_id = $1 OR (s.router_id IS NULL AND s.kind = 'hotspot' AND s.isp_id = $2))
			AND s.expires_at > now() AND NOT s.is_disabled LIMIT 800`, rt.id, rt.isp)
	if err != nil {
		return Readings{}, err
	}
	defer q.Close()
	out := Readings{Radios: map[string]Radio{}, Leases: map[string]string{}, Queues: map[string]Queue{}}
	for q.Next() {
		var id, kind, username, mac string
		var assigned bool
		var planKbps int
		if err := q.Scan(&id, &kind, &username, &mac, &assigned, &planKbps); err != nil {
			return out, err
		}
		if !assigned {
			n, _ := strconv.ParseUint(strings.ReplaceAll(id, "-", "")[:8], 16, 64)
			if int(n%uint64(max(1, len(peers)))) != mine {
				continue
			}
		}
		rng := seeded(id)
		offline := 0.35
		if kind == "pppoe" {
			offline = 0.12
		}
		if rng.Float64() < offline {
			continue // offline right now (for home customers this becomes "paid but not connected")
		}
		trait := rng.Float64()
		if mac == "" {
			parts := []string{"02"}
			for range 5 {
				parts = append(parts, fmt.Sprintf("%02X", rng.IntN(256)))
			}
			mac = strings.Join(parts, ":")
		}
		flaky := kind == "pppoe" && trait < 0.06
		// a steady session keeps counting up; a flaky one restarts every few minutes
		uptime := between(rng, 600, 9*86400) + (minute%20000)*60
		if flaky {
			uptime = (minute%3)*60 + 20
		}
		signal := between(rng, -71, -48)
		if trait >= 0.06 && trait < 0.13 {
			signal = between(rng, -84, -77)
		}
		plan := int64(planKbps) * 1000
		capless := trait >= 0.13 && trait < 0.16
		use := rng.Float64()
		down := int64(float64(plan) * use * 0.9)
		if capless && use > 0.5 {
			down = int64(float64(plan) * 1.4)
		}
		login := username
		if login == "" {
			login = mac
		}
		if kind == "pppoe" {
			out.PPP = append(out.PPP, PPP{username, mac, fmt.Sprintf("10.20.%d.%d", rng.IntN(10), between(rng, 2, 250)), uptime})
		} else {
			out.Hotspot = append(out.Hotspot, Hotspot{login, mac, fmt.Sprintf("10.5.%d.%d", between(rng, 50, 60), between(rng, 2, 250)),
				between(rng, 60, 3*3600) + (minute%180)*60, rng.IntN(121)})
		}
		sig := signal
		out.Radios[mac] = Radio{&sig, []string{"wifi1", "wifi2", "cap-east", "cap-west"}[rng.IntN(4)]}
		out.Leases[mac] = hosts[rng.IntN(len(hosts))]
		if !capless {
			used := int64(float64(uptime) * float64(plan) / 8 * (0.02 + rng.Float64()*0.13)) // bytes this session, roughly
			out.Queues[login] = Queue{DownBps: down, CapBps: plan, DownBytes: used, UpBytes: used / int64(between(rng, 6, 12)), UpBps: down / int64(between(rng, 4, 9))}
		}
	}
	return out, q.Err()
}
