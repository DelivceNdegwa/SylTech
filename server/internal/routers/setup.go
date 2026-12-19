package routers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// The hotspot's sign-in page: sends the customer to the ISP's Syltech page. Platform staff can change it
// (Platform → Settings → Router setup, stored in routers_setuptemplate); this is the default.
const defaultHotspotLogin = `<html><head><meta http-equiv="refresh" content="0; url={{portal_url}}?mac=$(mac)&ip=$(ip)&login=$(link-login-only)&dst=$(link-orig-esc)"></head><body><a href="{{portal_url}}?mac=$(mac)&ip=$(ip)&login=$(link-login-only)&dst=$(link-orig-esc)">Continue</a></body></html>`

var placeholder = regexp.MustCompile(`\{\{\s*([a-z0-9_]+)\s*\}\}`)

// fill replaces each {{name}} literally (no template language); a placeholder without a value is an error.
func fill(body string, values map[string]string) (string, error) {
	var missing string
	out := placeholder.ReplaceAllStringFunc(body, func(m string) string {
		name := placeholder.FindStringSubmatch(m)[1]
		v, ok := values[name]
		if !ok {
			missing = name
		}
		return v
	})
	if missing != "" {
		return "", fmt.Errorf("no value for {{%s}}", missing)
	}
	return out, nil
}

// Site is where routers' hotspots send customers.
type Site struct {
	URL              string // SITE_URL
	WGPublicEndpoint string // host:port routers dial; its host is allowed through the hotspot when it's an IP
}

type templateCache struct {
	mu   sync.Mutex
	body string
	at   time.Time
}

var hotspotTemplate templateCache

// hotspotPage is the sign-in page template in use (saved, or the default), cached for a minute.
func (rs *Routers) hotspotPage(ctx context.Context) (string, error) {
	hotspotTemplate.mu.Lock()
	defer hotspotTemplate.mu.Unlock()
	if hotspotTemplate.body != "" && time.Since(hotspotTemplate.at) < time.Minute {
		return hotspotTemplate.body, nil
	}
	var body string
	err := rs.Store.DB.QueryRow(ctx, `SELECT body FROM routers_setuptemplate WHERE key = 'hotspot_login'`).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		body, err = defaultHotspotLogin, nil
	}
	if err != nil {
		return "", err
	}
	hotspotTemplate.body, hotspotTemplate.at = body, time.Now()
	return body, nil
}

// hotspotTarget is where an ISP's hotspots should point now: the rendered sign-in page, the site's host, the
// server IP and a fingerprint of the three (the same as apps.routers.tasks.hotspot_target, so hotspots Django set
// up aren't rewritten for nothing).
func (rs *Routers) hotspotTarget(ctx context.Context, slug string) (page, host, ip, digest string, err error) {
	site := strings.TrimRight(rs.Site.URL, "/")
	if h, _, e := net.SplitHostPort(rs.Site.WGPublicEndpoint); e == nil && net.ParseIP(h).To4() != nil {
		ip = h
	}
	if u, e := url.Parse(site); e == nil {
		host = u.Hostname()
	}
	body, err := rs.hotspotPage(ctx)
	if err != nil {
		return
	}
	if page, err = fill(body, map[string]string{"portal_url": site + "/portal/" + slug}); err != nil {
		return
	}
	sum := sha256.Sum256([]byte(page + "|" + host + "|" + ip))
	return page, host, ip, hex.EncodeToString(sum[:])[:32], nil
}

// WifiName is a valid Wi-Fi name: printable, single spaces, at most 32 bytes (the Wi-Fi limit).
func WifiName(name string) string {
	clean := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, name)), " ")
	for len(clean) > 32 {
		r := []rune(clean)
		clean = strings.TrimRight(string(r[:len(r)-1]), " ")
	}
	if clean == "" {
		return "Wi-Fi"
	}
	return clean
}

// Setups runs every hotspot or PPPoE setup marked pending: by verify (first time online, or the hotspot no longer
// points here) or by the router page's buttons. The database is the to-do list, so nothing is lost on a restart.
func (rs *Routers) Setups(ctx context.Context) error {
	rows, err := rs.Store.DB.Query(ctx, `SELECT id::text FROM routers_router
		WHERE (hotspot_state = 'pending' OR pppoe_state = 'pending') AND connection <> 'demo' AND enabled`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Go(func() {
			if err := rs.setup(ctx, id); err != nil && ctx.Err() == nil {
				slog.Warn("router setup failed", "router", id, "err", err)
			}
		})
	}
	wg.Wait()
	return rows.Err()
}

func (rs *Routers) setup(ctx context.Context, id string) error {
	unlock, ok := rs.lock(id)
	if !ok {
		return nil // busy with another job: still pending, so the next round picks it up
	}
	release, err := rs.slot(ctx)
	if err != nil {
		unlock()
		return err
	}
	var hsState, ppState, slug, wifi, ispWifi, ispName string
	err = rs.Store.DB.QueryRow(ctx, `SELECT r.hotspot_state, r.pppoe_state, i.slug, r.wifi_name, i.wifi_name, i.name
		FROM routers_router r JOIN tenancy_isp i ON i.id = r.isp_id WHERE r.id = $1`, id).
		Scan(&hsState, &ppState, &slug, &wifi, &ispWifi, &ispName)
	if err != nil {
		release()
		unlock()
		return err
	}
	t, err := rs.load(ctx, id)
	if err != nil {
		release()
		unlock()
		return err
	}
	c, dialErr := rs.dial(t)
	if c != nil {
		defer c.Close()
	}
	hotspotReady, pppoeDone := false, false
	if hsState == "pending" {
		res := Result{"failed", fmt.Sprintf("Syltech couldn't reach the router to set up the hotspot (%v).", dialErr)}
		var target string
		if dialErr == nil {
			page, host, ip, digest, err := rs.hotspotTarget(ctx, slug)
			if err != nil {
				release()
				unlock()
				return err
			}
			name := wifi
			if name == "" {
				name = ispWifi
			}
			if name == "" {
				name = ispName
			}
			if res, err = SetupHotspot(c, WifiName(name), page, host, ip); err != nil {
				res = Result{"failed", fmt.Sprintf("Syltech couldn't reach the router to set up the hotspot (%v).", err)}
			}
			if res.State == "ready" {
				target = digest
			}
		}
		if err := rs.record(ctx, id, "hotspot", res, Set{"hotspot_target", target}); err != nil {
			slog.Warn("couldn't save hotspot result", "router", id, "err", err)
		}
		hotspotReady = res.State == "ready"
	}
	if ppState == "pending" {
		res := Result{"failed", fmt.Sprintf("Syltech couldn't reach the router to set up PPPoE (%v).", dialErr)}
		if dialErr == nil {
			if res, err = SetupPPPoE(c); err != nil {
				res = Result{"failed", fmt.Sprintf("Syltech couldn't reach the router to set up PPPoE (%v).", err)}
			}
		}
		if err := rs.record(ctx, id, "pppoe", res); err != nil {
			slog.Warn("couldn't save PPPoE result", "router", id, "err", err)
		}
		pppoeDone = res.State == "ready" || res.State == "existing"
	}
	release()
	unlock()
	if pppoeDone { // re-sync packages so their speed profiles hand out this PPPoE server's addresses
		if _, err := rs.Store.DB.Exec(ctx, `UPDATE routers_router SET packages_changed_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
	}
	if hotspotReady { // read the new Wi-Fi state onto the router page
		_, err := rs.Verify(ctx, id)
		return err
	}
	return nil
}

// record saves a setup's outcome (hotspot_state/note or pppoe_state/note) and logs it as a router event.
func (rs *Routers) record(ctx context.Context, id string, kind Column, res Result, more ...Set) error {
	return pgx.BeginFunc(ctx, rs.Store.DB, func(tx pgx.Tx) error {
		args := []any{id, res.State, truncate(res.Note, 255)}
		extra := ""
		for _, f := range more {
			args = append(args, f.Val)
			extra += fmt.Sprintf(", %s = $%d", f.Col, len(args))
		}
		if _, err := tx.Exec(ctx, `UPDATE routers_router SET `+string(kind)+`_state = $2, `+string(kind)+`_note = $3`+extra+` WHERE id = $1`, args...); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO routers_routerevent (router_id, kind, message, created_at) VALUES ($1, $2, $3, now())`,
			id, kind, truncate(res.Note, 255))
		return err
	})
}
