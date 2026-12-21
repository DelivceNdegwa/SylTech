package api

// Demo providers for trying the customer journey on a development machine (`syld demo`; never on a server).
// Each gets an owner account, hotspot and home packages, routers on the map with no device behind them (they stay
// "online" and every sync "succeeds"), a believable 90 days of outages, customers with 45 days of sales, simulated
// M-Pesa (prompts are answered on /dev/phone), SMS to the test phone, a few voucher codes and two named customers
// to sign in as. The Go tests use these rows too. `syld demo remove` deletes them and everything they own.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math/big"
	mrand "math/rand/v2"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/geo"
	"syltech/internal/keyring"
	"syltech/internal/payments"
)

type demoSite struct {
	name            string
	lat, lng, reach float64
	board           string
}

type demoProvider struct {
	name  string
	sites []demoSite
	tier  string
	homes bool
}

var demoProviders = []demoProvider{
	{"Mtaani Wi-Fi", []demoSite{{"Githurai 45", -1.2050, 36.9150, 2.5, "hAP ac²"}, {"Kahawa West", -1.1856, 36.9046, 2.5, "hAP ac²"},
		{"Zimmerman", -1.2117, 36.8941, 2.0, "hAP ax²"}}, "cheap", false},
	{"Roysambu Net", []demoSite{{"Roysambu", -1.2182, 36.8876, 3.0, "RB4011"}, {"Kasarani", -1.2215, 36.8986, 3.0, "RB951Ui-2HnD"}},
		"standard", true},
	{"Juja Fibre", []demoSite{{"Juja town", -1.0985, 37.0110, 3.0, "CCR2004"}, {"Gachororo", -1.1150, 37.0350, 2.5, "hAP ac²"},
		{"Ruiru bypass", -1.1550, 36.9800, 2.5, "RB951Ui-2HnD"}}, "standard", true},
	{"Eastlands Air", []demoSite{{"Umoja", -1.2820, 36.8970, 2.5, "hAP ax³"}, {"Kayole", -1.2750, 36.9150, 2.5, "hAP ac²"},
		{"Donholm", -1.2950, 36.8850, 2.5, "hAP ac²"}, {"Utawala", -1.2850, 36.9600, 3.0, "RB4011"}}, "cheap", false},
	{"Westside Wi-Fi", []demoSite{{"Kangemi", -1.2650, 36.7450, 2.5, "hAP ac²"}, {"Ruaka", -1.2072, 36.7790, 3.0, "RB4011"}},
		"premium", true},
}

type demoPkg struct {
	name           string
	price, value   int
	unit           string
	mbps, devices  int
	kind, id       string
	priceCents     int64
	validitySecond float64
}

var demoHotspot = map[string][]demoPkg{
	"cheap": {{name: "30 Minutes", price: 10, value: 30, unit: "minutes", mbps: 3, devices: 1}, {name: "1 Hour", price: 15, value: 1, unit: "hours", mbps: 3, devices: 1},
		{name: "3 Hours", price: 30, value: 3, unit: "hours", mbps: 3, devices: 1}, {name: "Full Day", price: 50, value: 24, unit: "hours", mbps: 3, devices: 1},
		{name: "Weekly", price: 250, value: 7, unit: "days", mbps: 3, devices: 2}},
	"standard": {{name: "1 Hour", price: 20, value: 1, unit: "hours", mbps: 5, devices: 1}, {name: "3 Hours", price: 40, value: 3, unit: "hours", mbps: 5, devices: 1},
		{name: "Full Day", price: 70, value: 24, unit: "hours", mbps: 5, devices: 1}, {name: "Weekly", price: 350, value: 7, unit: "days", mbps: 5, devices: 2},
		{name: "Monthly", price: 1000, value: 30, unit: "days", mbps: 5, devices: 2}},
	"premium": {{name: "1 Hour", price: 30, value: 1, unit: "hours", mbps: 10, devices: 1}, {name: "Full Day", price: 100, value: 24, unit: "hours", mbps: 10, devices: 2},
		{name: "Weekly", price: 500, value: 7, unit: "days", mbps: 10, devices: 3}, {name: "Monthly", price: 1500, value: 30, unit: "days", mbps: 10, devices: 3}},
}

var demoHome = []demoPkg{{name: "Home 5 Mbps", price: 1500, mbps: 5}, {name: "Home 10 Mbps", price: 2200, mbps: 10},
	{name: "Home 20 Mbps", price: 3500, mbps: 20}}

var unitSeconds = map[string]float64{"minutes": 60, "hours": 3600, "days": 86400, "months": 30 * 86400}

const demoSMSProvider = "Test phone (development)" // messages.demoProvider: lands on /dev/phone, nothing leaves the machine

// seeded: the same provider gets the same customers and history every time (as Python's random.Random(name) did).
func seeded(name string) *mrand.Rand {
	h := fnv.New64a()
	_, _ = h.Write([]byte(name))
	return mrand.New(mrand.NewPCG(h.Sum64(), 0x5eed))
}

func token(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func demoSlug(name string) string {
	s := strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(name), " ", "-"), "é", "e")
	s = strings.ReplaceAll(s, "--", "-")
	var b strings.Builder
	for _, r := range demoPrefix + s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Demo seeds or removes the demo providers.
type Demo struct {
	DB   *pgxpool.Pool
	Ring *keyring.Ring
}

// Seed creates (or starts over) every demo provider and returns their sign-ins and voucher codes, by name.
func (d *Demo) Seed(ctx context.Context) (map[string]any, error) {
	out := map[string]any{}
	for _, p := range demoProviders {
		acc, err := d.provider(ctx, p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.name, err)
		}
		out[p.name] = acc
	}
	_, err := d.DB.Exec(ctx, `SELECT pg_notify('syld_forget', 'near')`) // a running syld's "providers near me"
	return out, err
}

// Remove deletes every demo provider, everything it owns and its owner's account.
func (d *Demo) Remove(ctx context.Context) (int, error) {
	rows, err := d.DB.Query(ctx, `SELECT id::text, owner_id::text FROM tenancy_isp WHERE slug LIKE 'demo-%'`)
	if err != nil {
		return 0, err
	}
	type pair struct{ isp, owner string }
	var all []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.isp, &p.owner); err != nil {
			return 0, err
		}
		all = append(all, p)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, p := range all {
		if err := d.wipe(ctx, p.isp, p.owner); err != nil {
			return 0, err
		}
	}
	return len(all), nil
}

// demoWipe: an ISP's rows, children first (every link to an ISP refuses a delete while rows point at it).
var demoWipe = []string{
	`DELETE FROM billing_invoiceentry WHERE invoice_id IN (SELECT id FROM billing_invoice WHERE isp_id = $1)
		OR payment_id IN (SELECT id FROM payments_mpesatransaction WHERE isp_id = $1)`,
	`DELETE FROM billing_invoice WHERE isp_id = $1`,
	`DELETE FROM subscribers_subscription WHERE isp_id = $1`,
	`DELETE FROM subscribers_voucher WHERE isp_id = $1`,
	`DELETE FROM subscribers_voucherbatch WHERE isp_id = $1`,
	`DELETE FROM devices_customerissue WHERE isp_id = $1`,
	`DELETE FROM devices_speedtest WHERE isp_id = $1`,
	`DELETE FROM support_ticketnote WHERE ticket_id IN (SELECT id FROM support_ticket WHERE isp_id = $1)`,
	`DELETE FROM support_ticket WHERE isp_id = $1`,
	`DELETE FROM support_platformticketnote WHERE ticket_id IN (SELECT id FROM support_platformticket WHERE isp_id = $1)`,
	`DELETE FROM support_platformticket WHERE isp_id = $1`,
	`DELETE FROM sms_message WHERE isp_id = $1`,
	`DELETE FROM sms_broadcast WHERE isp_id = $1`,
	`DELETE FROM sms_template WHERE isp_id = $1`,
	`DELETE FROM sms_ispsms WHERE isp_id = $1`,
	`DELETE FROM payments_mpesatransaction WHERE isp_id = $1`,
	`DELETE FROM payments_mpesaconfig WHERE isp_id = $1`,
	`DELETE FROM payments_kopokopoconfig WHERE isp_id = $1`,
	`DELETE FROM payments_paymentprofile WHERE isp_id = $1`,
	`DELETE FROM subscribers_subscriber WHERE isp_id = $1`,
	`DELETE FROM subscribers_customeraccount WHERE isp_id = $1`,
	`DELETE FROM routers_routerincident WHERE isp_id = $1`,
	`DELETE FROM routers_router WHERE isp_id = $1`,
	`DELETE FROM packages_package WHERE isp_id = $1`,
	`DELETE FROM packages_bandwidth WHERE isp_id = $1`,
	`DELETE FROM notifications_notification WHERE isp_id = $1`,
	`DELETE FROM mail_email WHERE isp_id = $1`,
	`DELETE FROM audit_auditlog WHERE isp_id = $1`,
	`DELETE FROM security_keyrotation WHERE isp_id = $1 OR old_key_id IN (SELECT id FROM security_datakey WHERE isp_id = $1)
		OR new_key_id IN (SELECT id FROM security_datakey WHERE isp_id = $1)`,
	`DELETE FROM security_datakey WHERE isp_id = $1`,
	`DELETE FROM tenancy_membership WHERE isp_id = $1`,
	`DELETE FROM tenancy_isp WHERE id = $1`,
}

func (d *Demo) wipe(ctx context.Context, isp, owner string) error {
	return pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		for _, q := range demoWipe {
			if _, err := tx.Exec(ctx, q, isp); err != nil {
				return fmt.Errorf("%s: %w", strings.Fields(q)[2], err)
			}
		}
		// only a demo owner's account (their own address), never anyone else's
		_, err := tx.Exec(ctx, `DELETE FROM accounts_user WHERE id = $1 AND email LIKE '%.demo.example.com'`, owner)
		return err
	})
}

func (d *Demo) provider(ctx context.Context, p demoProvider) (map[string]any, error) {
	slug := demoSlug(p.name)
	email := "owner@" + strings.TrimPrefix(slug, demoPrefix) + ".demo.example.com"
	password := token(12)
	var oldISP, oldOwner string
	err := d.DB.QueryRow(ctx, `SELECT id::text, owner_id::text FROM tenancy_isp WHERE slug = $1`, slug).Scan(&oldISP, &oldOwner)
	if err == nil {
		if err := d.wipe(ctx, oldISP, oldOwner); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	var isp string
	var hot, homes []demoPkg
	var routerIDs []string
	err = pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		var user string
		if err := tx.QueryRow(ctx, `INSERT INTO accounts_user (id, password, is_superuser, email, full_name, phone, is_active, is_staff,
				is_platform_admin, date_joined, token_version, tour, platform_role)
			VALUES (gen_random_uuid(), $1, false, $2, $3, '+254700000000', true, false, false, now(), 0, '{}', '') RETURNING id::text`,
			hash, email, p.name+" owner").Scan(&user); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO tenancy_isp (created_at, updated_at, id, name, slug, email, phone, country, status,
				tier_started_at, owner_id, tier_id, addons, notify_prefs, wifi_name)
			SELECT now(), now(), gen_random_uuid(), $1, $2, $3, '+254700000000', 'KE', 'active', now(), $4, t.id,
				'{"sms": false, "reports": true, "vouchers": true}', '{}', ''
			FROM tenancy_tier t ORDER BY t.is_default_signup AND t.is_active DESC, t.id LIMIT 1 RETURNING id::text`,
			p.name, slug, email, user).Scan(&isp); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO tenancy_membership (created_at, updated_at, role, is_active, isp_id, user_id)
			VALUES (now(), now(), 'owner', true, $1, $2)`, isp, user); err != nil {
			return err
		}
		bandwidths := map[int]string{}
		bandwidth := func(mbps int) (string, error) {
			if id, ok := bandwidths[mbps]; ok {
				return id, nil
			}
			var id string
			err := tx.QueryRow(ctx, `INSERT INTO packages_bandwidth (created_at, updated_at, id, name, download_kbps, upload_kbps, isp_id)
				VALUES (now(), now(), gen_random_uuid(), $1, $2, $3, $4) RETURNING id::text`,
				fmt.Sprintf("%d Mbps", mbps), mbps*1000, max(1, mbps/2)*1000, isp).Scan(&id)
			bandwidths[mbps] = id
			return id, err
		}
		add := func(pk demoPkg, kind string) (demoPkg, error) {
			bw, err := bandwidth(pk.mbps)
			if err != nil {
				return pk, err
			}
			pk.kind, pk.priceCents = kind, int64(pk.price)*100
			if kind == "pppoe" {
				pk.value, pk.unit, pk.devices = 1, "months", 1
			}
			pk.validitySecond = float64(pk.value) * unitSeconds[pk.unit]
			err = tx.QueryRow(ctx, `INSERT INTO packages_package (created_at, updated_at, id, kind, name, description, price, validity_value,
					validity_unit, shared_users, address_pool, is_active, all_routers, bandwidth_id, isp_id, allow_broadcasts)
				VALUES (now(), now(), gen_random_uuid(), $1, $2, '', $3, $4, $5, $6, '', true, true, $7, $8, true) RETURNING id::text`,
				kind, pk.name, pk.price, pk.value, pk.unit, pk.devices, bw, isp).Scan(&pk.id)
			return pk, err
		}
		for _, pk := range demoHotspot[p.tier] {
			made, err := add(pk, "hotspot")
			if err != nil {
				return err
			}
			hot = append(hot, made)
		}
		if p.homes {
			for _, pk := range demoHome {
				made, err := add(pk, "pppoe")
				if err != nil {
					return err
				}
				homes = append(homes, made)
			}
		}
		mode := "hotspot"
		if p.homes {
			mode = "both"
		}
		for i, s := range p.sites {
			enc, err := d.Ring.Master.Encrypt(token(21))
			if err != nil {
				return err
			}
			area, _ := geo.Locate(s.lat, s.lng)
			ports := make([]map[string]any, 5)
			for n := range ports {
				ports[n] = map[string]any{"name": fmt.Sprintf("ether%d", n+1), "running": n+1 <= 2+i%2}
			}
			stats := map[string]any{"sampled_at": float64(now.UnixNano()) / 1e9, "clients": map[string]int{"hotspot": 0, "pppoe": 0, "dhcp": 0,
				"wireless": 0, "total": 0}, "connections": 0, "rx_bps": 0, "tx_bps": 0, "errors_total": 0, "errors_delta": 0,
				"tunnel_errors_delta": 0, "interfaces": []any{}}
			suffix := "Tower"
			if i == 0 {
				suffix = "POP"
			}
			var id string
			if err := tx.QueryRow(ctx, `INSERT INTO routers_router (id, isp_id, created_at, updated_at, name, site, mode, status,
					connection, wg_public_key, wg_private_key_enc, host, api_port, api_username, api_password_enc,
					identity, board_name, model, serial, ros_version, architecture, uptime, last_error, wg_endpoint, ports, stats,
					package_sync_error, packages_changed_at, packages_synced_at, package_profiles, latitude, longitude, reach_km, enabled,
					county, subcounty, ward, ovpn_password_enc, tunnel, radios, wifi_error, wifi_name, hotspot_note, hotspot_state,
					pppoe_note, pppoe_state, hotspot_target, cpu_load, memory_total, memory_free, first_online_at, last_seen_at)
				VALUES (gen_random_uuid(), $1, now(), now(), $2, $3, $4, 'online', 'demo', '', '', '', 8728, 'syltech-api', $5,
					$6, $7, $7, '', '7.16.2 (stable)', 'arm', $8, '', '', $9, $10, '', now(), now(), '{}', $11, $12, $13, true,
					$14, $15, $16, '', 'wireguard', '[]', '', '', '', '', '', '', '', $17, 268435456, $18, $19, now())
				RETURNING id::text`, isp, s.name+" "+suffix, s.name, mode, enc, fmt.Sprintf("%s-%d", slug, i+1), s.board,
				fmt.Sprintf("%dd%dh", 3+i*5, i+2), ports, stats, s.lat, s.lng, s.reach, area.County, area.Subcounty, area.Ward,
				4+i*3, 150000000-i*9000000, now.Add(-120*24*time.Hour)).Scan(&id); err != nil {
				return err
			}
			routerIDs = append(routerIDs, id)
			if err := demoHistory(ctx, tx, isp, id, slug, seeded(fmt.Sprintf("%s-%d", slug, i)), i == len(p.sites)-1, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// simulated M-Pesa: placeholder keys under the ISP's own key; prompts never leave the machine (debug + demo slug)
	encs := make([]string, 3)
	for i := range encs {
		if encs[i], err = d.Ring.Encrypt(ctx, &isp, "demo-not-a-real-key"); err != nil {
			return nil, err
		}
	}
	smsKey, err := d.Ring.Encrypt(ctx, &isp, "demo")
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO payments_mpesaconfig (id, created_at, updated_at, isp_id, environment, secrets_version,
				last_test_message, till_number, consumer_key_enc, consumer_secret_enc, passkey_enc, kind, shortcode, account_label,
				c2b_error, use_direct, use_prompts, c2b_shortcode, secrets_set_at)
			VALUES (gen_random_uuid(), now(), now(), $1, 'sandbox', 1, '', '', $2, $3, $4, 'paybill', '174379', '', '', false, true, '', now())`,
			isp, encs[0], encs[1], encs[2]); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO payments_paymentprofile (created_at, updated_at, gateway, isp_id)
			VALUES (now(), now(), 'mpesa', $1)`, isp); err != nil {
			return err
		}
		if err := demoCustomers(ctx, tx, isp, routerIDs, hot, homes, seeded(slug), now); err != nil {
			return err
		}
		// SMS to the test phone page
		var provider string
		if err := tx.QueryRow(ctx, `WITH made AS (
				INSERT INTO sms_provider (id, name, website, status, method, url, body_format, headers, params, secret_fields, sender_label,
					phone_format, success_path, success_values, message_id_path, error_path, notes, builtin, version, last_test_message,
					created_at, updated_at)
				SELECT gen_random_uuid(), $1::text, '', 'verified', 'POST', 'https://sms.example.com/send', 'json', '{}',
					'{"to": "{{to}}", "message": "{{message}}"}', '[{"key": "api_key", "label": "API key (anything)"}]', 'Sender ID',
					'254', '', '[]', '', '', 'Development only: messages appear on the test phone page.', false, 1, '', now(), now()
				WHERE NOT EXISTS (SELECT 1 FROM sms_provider WHERE name = $1::text) RETURNING id)
			SELECT id::text FROM made UNION ALL SELECT id::text FROM sms_provider WHERE name = $1::text LIMIT 1`, demoSMSProvider).Scan(&provider); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE tenancy_isp SET addons = addons || '{"sms": true}' WHERE id = $1`, isp); err != nil {
			return err
		}
		sender := strings.ReplaceAll(strings.ToUpper(p.name), " ", "")
		if len(sender) > 11 {
			sender = sender[:11]
		}
		_, err := tx.Exec(ctx, `INSERT INTO sms_ispsms (isp_id, provider_id, secrets, sender_id, enabled, system_alerts, alert_phone,
				last_test_message, updated_at)
			VALUES ($1, $2, $3, $4, true, true, '254700000001', '', now())`, isp, provider, map[string]string{"api_key": smsKey}, sender)
		return err
	})
	if err != nil {
		return nil, err
	}
	showcase, err := d.showcase(ctx, isp, hot, homes)
	if err != nil {
		return nil, err
	}
	// ten voucher codes for the first hotspot package
	var codes []string
	err = pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		var batch string
		if err := tx.QueryRow(ctx, `INSERT INTO subscribers_voucherbatch (id, created_at, updated_at, isp_id, name, package_id, count,
				purpose, issued_to, note, for_phone)
			VALUES (gen_random_uuid(), now(), now(), $1, 'Demo cards', $2, 10, 'sale', '', '', '') RETURNING id::text`,
			isp, hot[0].id).Scan(&batch); err != nil {
			return err
		}
		if err := makeCodes(ctx, tx, isp, batch, hot[0].id, 10); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT code FROM subscribers_voucher WHERE batch_id = $1 ORDER BY id`, batch)
		if err != nil {
			return err
		}
		codes, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `SELECT pg_notify('syld_forget', $1)`, "portal:"+slug)
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"workspace": slug, "dashboard_email": email, "dashboard_password": password,
		"vouchers": map[string]any{hot[0].name: codes}, "customers": showcase}, nil
}

// demoHistory: 90 days of outages, mostly short evening blips (power) and now and then a long one. The last router
// of "Eastlands Air" is down right now, so the dashboard has something urgent.
func demoHistory(ctx context.Context, tx pgx.Tx, isp, router, slug string, rng *mrand.Rand, flaky bool, now time.Time) error {
	n := 4 + rng.IntN(6)
	if flaky {
		n *= 3
	}
	hours := []int{6, 7, 18, 19, 19, 20, 21, 2, 13}
	lengths := []int{2, 4, 6, 9, 14, 22, 35, 50, 95, 240}
	for range n {
		start := now.Add(-time.Duration((0.5 + rng.Float64()*88.5) * float64(24*time.Hour))).In(time.UTC)
		start = time.Date(start.Year(), start.Month(), start.Day(), hours[rng.IntN(len(hours))], rng.IntN(60), 0, 0, time.UTC)
		if start.After(now.Add(-2 * time.Hour)) {
			continue
		}
		mins := lengths[rng.IntN(len(lengths))]
		if rng.Float64() >= 0.9 {
			mins = 300 + rng.IntN(601)
		}
		sev := "low"
		if mins >= 60 {
			sev = "critical"
		} else if mins >= 15 {
			sev = "high"
		}
		notified := ""
		if mins >= 3 {
			notified = sev
		}
		if _, err := tx.Exec(ctx, `INSERT INTO routers_routerincident (isp_id, router_id, cause, started_at, ended_at, customers,
				severity, notified, note) VALUES ($1, $2, 'offline', $3, $4, $5, $6, $7, '')`,
			isp, router, start, start.Add(time.Duration(mins)*time.Minute), rng.IntN(41), sev, notified); err != nil {
			return err
		}
	}
	if flaky && slug == "demo-eastlands-air" {
		if _, err := tx.Exec(ctx, `UPDATE routers_router SET status = 'offline' WHERE id = $1`, router); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO routers_routerincident (isp_id, router_id, cause, started_at, customers, severity, notified, note)
			VALUES ($1, $2, 'offline', $3, 34, 'low', '', '')`, isp, router, now.Add(-25*time.Minute))
		return err
	}
	return nil
}

// demoCustomers: customers and 45 days of sales, so the Customers and Payments pages have something to show:
// hotspot phones buying hours and days (mostly evenings), some failed prompts, and home customers on monthly
// packages, a few about to run out. Written with COPY: thousands of rows in a few round trips.
func demoCustomers(ctx context.Context, tx pgx.Tx, isp string, routerIDs []string, hot, homes []demoPkg, rng *mrand.Rand, now time.Time) error {
	type sub struct {
		id, kind, username, phone, mac, name, router, location string
		lat, lng                                               *float64
		county, subcounty, ward                                string
		created                                                time.Time
		pkg                                                    *demoPkg
		expires                                                *time.Time
	}
	var subs []*sub
	codes := map[string]bool{}
	phone := func() string { return fmt.Sprintf("2547%d", 10000000+rng.IntN(90000000)) }
	for range 40 + rng.IntN(51) {
		code := ""
		for code == "" || codes[code] {
			b := make([]byte, 6)
			for i := range b {
				b[i] = loginAlphabet[rng.IntN(len(loginAlphabet))]
			}
			code = string(b)
		}
		codes[code] = true
		mac := "02"
		for range 5 {
			mac += fmt.Sprintf(":%02X", rng.IntN(256))
		}
		subs = append(subs, &sub{id: newID(), kind: "hotspot", username: code, phone: phone(), mac: mac,
			created: now.Add(-time.Duration(rng.Float64() * 45 * float64(24*time.Hour)))})
	}
	if len(homes) > 0 {
		for n := range 5 + rng.IntN(14) {
			i := rng.IntN(len(routerIDs))
			var site string
			var lat, lng float64
			if err := tx.QueryRow(ctx, `SELECT site, latitude::float8, longitude::float8 FROM routers_router WHERE id = $1`,
				routerIDs[i]).Scan(&site, &lat, &lng); err != nil {
				return err
			}
			s := &sub{id: newID(), kind: "pppoe", username: fmt.Sprintf("home%d", n+1), name: fmt.Sprintf("Home customer %d", n+1),
				phone: phone(), router: routerIDs[i], location: site, created: now.Add(-time.Duration((5 + rng.Float64()*85) * float64(24*time.Hour)))}
			if rng.Float64() < 0.7 { // most homes have a pin, near their router
				la, lo := lat+float64(int((rng.Float64()*0.016-0.008)*1e5))/1e5, lng+float64(int((rng.Float64()*0.016-0.008)*1e5))/1e5
				s.lat, s.lng = &la, &lo
				a, _ := geo.Locate(la, lo)
				s.county, s.subcounty, s.ward = a.County, a.Subcounty, a.Ward
			}
			subs = append(subs, s)
		}
	}
	var subRows, txRows, periodRows [][]any
	times := []int{7, 12, 17, 18, 19, 20, 21, 22}
	receipt := func() string {
		const a = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
		b := []byte("SIM0000000")
		for i := 3; i < len(b); i++ {
			b[i] = a[rng.IntN(len(a))]
		}
		return string(b)
	}
	failCodes := []string{"1032", "1032", "1037", "2001", "1"}
	paid := func(s *sub, pk *demoPkg, at time.Time) string {
		id := newID()
		txRows = append(txRows, []any{id, at, at, isp, "subscriber", cut(pk.name, 12), s.phone, exactCents(pk.priceCents),
			exactCents(pk.priceCents), "paid", token(24), "", "0", "", "mpesa", false, "", map[string]any{}, token(24),
			&at, &at, ptr(receipt())})
		return id
	}
	for _, s := range subs {
		pool := hot
		if s.kind == "pppoe" {
			pool = homes
		}
		t := s.created
		var last *demoPkg
		var lastEnd time.Time
		for t.Before(now) {
			var pk *demoPkg
			if s.kind == "hotspot" && rng.Float64() < 0.7 {
				pk = &pool[rng.IntN(min(3, len(pool)))]
			} else {
				pk = &pool[rng.IntN(len(pool))]
			}
			start := time.Date(t.Year(), t.Month(), t.Day(), times[rng.IntN(len(times))], rng.IntN(60), t.Second(), 0, t.Location())
			if start.After(now) {
				break
			}
			end := start.Add(time.Duration(pk.validitySecond * float64(time.Second)))
			tries := 1
			if rng.Float64() >= 0.8 {
				tries = 2
			}
			for range tries { // some customers cancel or mistype first
				if rng.Float64() < 0.2 {
					at := start.Add(-2 * time.Minute)
					txRows = append(txRows, []any{newID(), at, at, isp, "subscriber", cut(pk.name, 12), s.phone,
						exactCents(pk.priceCents), exactCents(pk.priceCents), "failed", token(24), "",
						failCodes[rng.IntN(len(failCodes))], "", "mpesa", false, "", map[string]any{}, token(24), nil, nil, nil})
				}
			}
			source := "payment"
			if s.kind == "hotspot" && rng.Float64() < 0.15 {
				source = "voucher"
			}
			var payment *string
			if source == "payment" {
				payment = ptr(paid(s, pk, start))
			}
			periodRows = append(periodRows, []any{newID(), start, start, isp, s.id, pk.id, pk.name, exactCents(pk.priceCents),
				start, end, source, payment})
			last, lastEnd = pk, end
			mean := 3.0
			if s.kind == "pppoe" {
				mean = 0.5
			}
			t = end.Add(time.Duration(rng.ExpFloat64() * mean * float64(24*time.Hour))) // days until they buy again
			if s.kind == "hotspot" && rng.Float64() < 0.25 {
				break // one-off visitors
			}
		}
		chance := 0.3
		if s.kind == "pppoe" {
			chance = 0.5
		}
		if (last == nil || lastEnd.Before(now)) && rng.Float64() < chance {
			// paying right now: bought recently enough that it hasn't run out
			pk := &pool[rng.IntN(len(pool))]
			length := time.Duration(pk.validitySecond * float64(time.Second))
			start := now.Add(-time.Duration(float64(length) * (0.05 + rng.Float64()*0.8)))
			if last == nil || start.After(lastEnd) {
				payment := paid(s, pk, start)
				periodRows = append(periodRows, []any{newID(), start, start, isp, s.id, pk.id, pk.name, exactCents(pk.priceCents),
					start, start.Add(length), "payment", &payment})
				last, lastEnd = pk, start.Add(length)
			}
		}
		var pkgID *string
		var expires, handled *time.Time
		if last != nil {
			pkgID, expires = &last.id, &lastEnd
			if !lastEnd.After(now) {
				handled = &now
			}
		}
		var router *string
		if s.router != "" {
			router = &s.router
		}
		var located *time.Time
		if s.lat != nil {
			located = &now
		}
		subRows = append(subRows, []any{s.id, s.created, s.created, isp, s.kind, s.name, s.phone, "", s.location, s.lat, s.lng,
			s.county, s.subcounty, s.ward, located, router, s.username, "", s.mac, "", false, exactCents(0), pkgID, expires, handled})
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"subscribers_subscriber"}, []string{"id", "created_at", "updated_at", "isp_id", "kind",
		"full_name", "phone", "email", "location", "latitude", "longitude", "county", "subcounty", "ward", "located_at", "router_id",
		"username", "password_enc", "mac_address", "notes", "is_disabled", "credit", "package_id", "expires_at", "expired_handled_at"},
		pgx.CopyFromRows(subRows)); err != nil {
		return err
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"payments_mpesatransaction"}, []string{"id", "created_at", "updated_at", "isp_id",
		"purpose", "reference", "phone", "amount", "charged_amount", "status", "callback_token", "merchant_request_id", "result_code",
		"failure_reason", "gateway", "test_mode", "fulfil_error", "meta", "public_token", "paid_at", "fulfilled_at", "receipt"},
		pgx.CopyFromRows(txRows)); err != nil {
		return err
	}
	_, err := tx.CopyFrom(ctx, pgx.Identifier{"subscribers_subscription"}, []string{"id", "created_at", "updated_at", "isp_id",
		"subscriber_id", "package_id", "package_name", "price", "starts_at", "expires_at", "source", "payment_id"},
		pgx.CopyFromRows(periodRows))
	return err
}

// showcase: two named customers to sign in as in a demo, both with a package running: a home (PPPoE) customer with
// a password, and a Wi-Fi customer whose name is also their password.
func (d *Demo) showcase(ctx context.Context, isp string, hot, homes []demoPkg) ([]map[string]any, error) {
	var made []map[string]any
	add := func(kind, username, name, phone, location, password string, pk demoPkg) error {
		enc := ""
		if password != "" {
			var err error
			if enc, err = d.Ring.Encrypt(ctx, &isp, password); err != nil {
				return err
			}
		}
		return pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
			var id string
			if err := tx.QueryRow(ctx, `INSERT INTO subscribers_subscriber (id, created_at, updated_at, isp_id, kind, full_name, phone,
					email, location, username, password_enc, mac_address, notes, is_disabled, credit, county, subcounty, ward)
				VALUES (gen_random_uuid(), now(), now(), $1, $2, $3, $4, '', $5, $6, $7, '', '', false, 0, '', '', '')
				RETURNING id::text`, isp, kind, name, phone, location, username, enc).Scan(&id); err != nil {
				return err
			}
			pkg, err := payments.LoadPackage(ctx, tx, isp, pk.id)
			if err != nil {
				return err
			}
			return payments.AssignPackage(ctx, tx, id, pkg, "manual", pkg.Price, nil)
		})
	}
	if len(homes) > 0 {
		pw := token(6)
		if err := add("pppoe", "jane.home", "Jane Wanjiru", "254711000001", "Roysambu, Lumumba Drive", pw, homes[0]); err != nil {
			return nil, err
		}
		made = append(made, map[string]any{"kind": "pppoe", "username": "jane.home", "password": pw, "package": homes[0].name})
	}
	for _, pk := range hot { // the cheapest one sold by the day
		if pk.unit == "days" {
			if err := add("hotspot", "brian", "Brian Otieno", "254711000002", "", "", pk); err != nil {
				return nil, err
			}
			made = append(made, map[string]any{"kind": "hotspot", "username": "brian", "password": "brian", "package": pk.name})
			break
		}
	}
	return made, nil
}

// exactCents: cents as an exact numeric(…, 2) for COPY.
func exactCents(cents int64) pgtype.Numeric {
	return pgtype.Numeric{Int: big.NewInt(cents), Exp: -2, Valid: true}
}

// DemoJSON is what `syld demo` writes for the developer (sign-ins and codes; never printed).
func DemoJSON(accounts map[string]any) ([]byte, error) { return json.MarshalIndent(accounts, "", "  ") }
