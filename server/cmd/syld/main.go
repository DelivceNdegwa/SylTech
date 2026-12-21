// syld is Syltech's server in one binary:
//
//	syld gateway   everything: brings the database up to date, then the API and the dashboard, payments, the
//	               router tunnel hubs (WireGuard + OpenVPN), router status, setups and package sync, the live
//	               picture of who is online, messages (email, SMS, broadcasts), expiry, outage alerts, invoices
//	syld migrate   only brings the database up to date (the same step gateway starts with)
//	syld demo [remove]
//	               development only: demo providers to try things with (sign-ins in .demo-accounts.json)
//	syld account admin|superuser
//	               makes the console's super admin (admin@) or the hidden root account (superuser@) if missing,
//	               with the password in SYLD_PASSWORD; prints "created" when it made one
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"syltech/internal/api"
	"syltech/internal/base"
	"syltech/internal/billing"
	"syltech/internal/fernet"
	"syltech/internal/keyring"
	"syltech/internal/live"
	"syltech/internal/messages"
	"syltech/internal/payments"
	"syltech/internal/routers"
	"syltech/internal/schema"
	"syltech/internal/subscribers"
	"syltech/internal/tunnel"
	"syltech/internal/watch"
	"syltech/internal/web"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: syld gateway | migrate | account admin|superuser | demo [remove]")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch os.Args[1] {
	case "gateway":
		err = gateway(ctx, base.Load())
	case "migrate":
		err = migrate(ctx, base.Load())
	case "account":
		err = account(ctx, base.Load(), os.Args[2:])
	case "demo":
		err = demo(ctx, base.Load(), os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		slog.Error("syld stopped", "err", err)
		os.Exit(1)
	}
}

func gateway(ctx context.Context, cfg base.Config) error {
	db, err := base.Connect(ctx, cfg.DatabaseURL, 8) // tunnels, health, setups and package syncs share it
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer db.Close()
	if err := schema.Migrate(ctx, db); err != nil {
		return fmt.Errorf("database schema: %w", err)
	}
	// watching itself: this run recorded (and a crash if the last one never said goodbye), samples every 15 s
	w := &watch.Watch{DB: db, Version: cfg.Version, CrashFile: filepath.Join(os.TempDir(), "syld-crash.txt")}
	w.Start(ctx)
	defer w.Stop()
	base.OnPanic = func(job string, p any, stack []byte) { w.Crash("job", job, p, stack) }
	go base.Every(ctx, "watch", watch.Every, w.Sample)
	go base.Every(ctx, "prune-watch", 24*time.Hour, w.Prune)

	keys, err := fernet.Parse(cfg.EncryptionKey)
	if err != nil {
		return fmt.Errorf("FIELD_ENCRYPTION_KEY: %w", err)
	}
	hub := &routers.Hub{Store: routers.Store{DB: db, SiteURL: cfg.SiteURL}, Keys: keys}

	if cfg.WGPrivateKey != "" {
		wg, err := tunnel.OpenWireGuard()
		if err != nil {
			return err
		}
		addr, err := wg.Up(cfg.WGPrivateKey, cfg.WGSubnet, cfg.WGPort)
		if err != nil {
			return fmt.Errorf("wg0: %w", err)
		}
		slog.Info("WireGuard hub up", "address", addr, "port", cfg.WGPort)
		hub.WG = wg
	}
	ovpn, err := tunnel.NewOpenVPN(cfg.OVPNDir, cfg.OVPNSubnet, cfg.OVPNPort)
	if err != nil {
		return err
	}
	hub.OVPN = ovpn
	go func() {
		// RouterOS 6 only: if OpenVPN can't run, WireGuard routers are unaffected.
		if err := ovpn.Run(ctx); err != nil {
			slog.Error("OpenVPN hub failed; RouterOS 6 routers can't connect", "err", err)
		}
	}()
	rs := &routers.Routers{Store: hub.Store, Keys: keys, Timeout: 5 * time.Second, Parallel: 32,
		Site: routers.Site{URL: cfg.SiteURL, WGPublicEndpoint: cfg.WGPublicEndpoint}, Ring: &keyring.Ring{DB: db, Master: keys}}
	var lv *live.Collector
	hub.Up = func(id string) {
		go func() {
			if out, err := rs.Verify(ctx, id); err != nil {
				slog.Warn("verify failed", "router", id, "err", err)
			} else {
				slog.Info("router verified", "router", id, "result", out)
				if lv != nil {
					_ = lv.CollectOne(ctx, id) // its customers show again now, not at the next round
				}
			}
		}()
	}

	go base.Every(ctx, "router-health", time.Minute, rs.Health)
	// hotspot/PPPoE setups marked pending (by verify or the router page) start within a few seconds
	go base.Every(ctx, "router-setup", 3*time.Second, rs.Setups)
	// packages and subscribers reach a router within seconds of a change (packages_changed_at is the queue)
	go base.Every(ctx, "package-sync", 2*time.Second, rs.PackageSyncs)
	// who's online on every router, once a minute; the API reads it from memory
	lv = &live.Collector{DB: db, Routers: rs}

	// the API and the dashboard (Caddy in front for HTTPS)
	if cfg.SecretKey == "" || cfg.SigningKey == "" {
		return errors.New("DJANGO_SECRET_KEY must be set")
	}
	// payments: prompts, the providers' callbacks, reconciling, and delivering what was paid for
	pay := &payments.Payments{DB: db, Vault: &payments.Vault{Ring: rs.Ring}, Site: cfg.SiteURL, Base: cfg.PublicURL,
		Debug: cfg.Debug, Hold: cfg.Hold}
	sender := pay.Sender()
	go base.Every(ctx, "payment-prompts", time.Second, sender.Send)
	go base.Every(ctx, "payment-reconcile", 30*time.Second, sender.Reconcile)
	go base.Every(ctx, "payment-fulfil", 2*time.Second, pay.Deliver)

	go api.Listen(ctx, db)
	apiHandler := api.New(db, rs.Ring, api.Config{SigningKey: cfg.SigningKey, SecretKey: cfg.SecretKey, Secure: !cfg.Debug, Debug: cfg.Debug,
		TrustedOrigins: cfg.TrustedOrigins, SiteURL: cfg.SiteURL, AccessTTL: cfg.AccessTTL, RefreshTTL: cfg.RefreshTTL,
		PlatformAccess: cfg.PlatformAccessTTL, PlatformRefresh: cfg.PlatformRefreshTTL, AllowDirect: cfg.AllowDirect,
		SetupBase: cfg.SetupBase, PublicBase: cfg.PublicURL, Hold: cfg.Hold, Scripts: routers.Scripts{Endpoint: cfg.WGPublicEndpoint, WGSubnet: cfg.WGSubnet,
			HubPublicKey: hubPublicKey(cfg.WGPrivateKey), OVPNSubnet: cfg.OVPNSubnet, OVPNPort: cfg.OVPNPort}}, pay)
	apiHandler.Live = lv
	if site, ok := web.New(); ok {
		apiHandler.Web = site
	} else {
		slog.Warn("this build has no dashboard (frontend/out wasn't copied in): serving the API only")
	}
	apiHandler.Routers = rs
	apiHandler.Watch = w
	apiSrv := apiHandler.HTTPServer(cfg.APIAddr)
	go func() {
		if err := apiSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("API failed", "err", err)
		}
	}()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = apiSrv.Shutdown(sctx) // finish requests in flight
	}()
	go base.Every(ctx, "live", time.Minute, lv.CollectAll)
	go base.Every(ctx, "paid-offline", 5*time.Minute, lv.PaidOffline)
	go base.Every(ctx, "speedtest-cleanup", time.Minute, rs.RemoveTestLogins)
	go base.Every(ctx, "prune-issues", 24*time.Hour, lv.Prune)
	go base.Every(ctx, "prune-samples", time.Hour, rs.PruneSamples)

	// messages: the rows marked queued are the to-do list, picked up within a few seconds
	ring := rs.Ring
	if cfg.Hold {
		slog.Warn("SYLD_OUTBOX=hold: no SMS or email will be sent")
	}
	mail := &messages.Mailer{DB: db, Hold: cfg.Hold, SMTP: messages.SMTP{Host: cfg.SMTPHost, Port: cfg.SMTPPort, User: cfg.SMTPUser,
		Password: cfg.SMTPPassword, From: cfg.MailFrom, StartTLS: cfg.SMTPStartTLS}}
	sms := &messages.Texter{DB: db, Ring: ring, Debug: cfg.Debug, Hold: cfg.Hold, Site: cfg.SiteURL}
	go base.Every(ctx, "email", 3*time.Second, mail.Deliver)
	go base.Every(ctx, "sms", 3*time.Second, sms.Deliver)
	go base.Every(ctx, "broadcasts", 3*time.Second, sms.Broadcasts)
	go base.Every(ctx, "expiry-reminders", time.Hour, sms.ExpiryReminders)
	go base.Every(ctx, "prune-messages", 24*time.Hour, func(ctx context.Context) error { return messages.Prune(ctx, db) })
	// server alerts to Syltech's super admins and tech staff, sent straight (not queued: the database may be the problem)
	alerts := &watch.Alerts{W: w, Extra: cfg.AlertEmails, Site: cfg.SiteURL,
		Send: func(ctx context.Context, to []string, subject, title string, lines []string) error {
			return mail.SendNow(to, messages.Email{Subject: subject, Title: title, Lines: lines, Kind: "server_alert"})
		}}
	go base.Every(ctx, "alerts", 30*time.Second, alerts.Check)

	// customers whose time ran out are cut off within seconds (their routers re-sync); outages escalate
	go base.Every(ctx, "expiry", 5*time.Second, (&subscribers.Expiry{DB: db, Text: sms}).Run)
	go base.Every(ctx, "escalate-outages", time.Minute, hub.Store.Escalate)
	go base.Every(ctx, "prune-outages", 24*time.Hour, hub.Store.PruneIncidents)
	// what ISPs pay Syltech: invoices opened and closed, trials warned and locked
	go base.Every(ctx, "invoices", time.Hour, (&billing.Invoices{DB: db, Site: cfg.SiteURL}).Roll)
	go base.Every(ctx, "trials", time.Minute, (&billing.Trials{DB: db, Site: cfg.SiteURL}).Run)
	// data keys: scheduled rotation, and retired keys destroyed after their day of grace
	go base.Every(ctx, "key-rotation", 5*time.Minute, rs.Ring.Scheduled)
	base.Every(ctx, "tunnels", 5*time.Second, hub.Tick)
	return nil
}

// hubPublicKey is the WireGuard hub's public key, which routers' scripts carry ("" without a hub key).
func hubPublicKey(private string) string {
	k, err := wgtypes.ParseKey(strings.TrimSpace(private))
	if err != nil {
		return ""
	}
	return k.PublicKey().String()
}

func migrate(ctx context.Context, cfg base.Config) error {
	db, err := base.Connect(ctx, cfg.DatabaseURL, 1)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer db.Close()
	return schema.Migrate(ctx, db)
}

func account(ctx context.Context, cfg base.Config, args []string) error {
	if len(args) != 1 || (args[0] != "admin" && args[0] != "superuser") {
		return errors.New("usage: syld account admin|superuser (password in SYLD_PASSWORD)")
	}
	password := os.Getenv("SYLD_PASSWORD")
	if len(password) < 12 {
		return errors.New("SYLD_PASSWORD must be at least 12 characters")
	}
	db, err := base.Connect(ctx, cfg.DatabaseURL, 1)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer db.Close()
	if err := schema.Migrate(ctx, db); err != nil {
		return err
	}
	root := args[0] == "superuser"
	name := "Syltech Admin"
	if root {
		name = "Syltech root"
	}
	created, err := api.CreatePlatformAccount(ctx, db, args[0]+"@syltech.co.ke", name, password, root)
	if err == nil && created {
		fmt.Println("created")
	}
	return err
}

func demo(ctx context.Context, cfg base.Config, args []string) error {
	if !cfg.Debug {
		return errors.New("demo providers exist only on a development machine (DJANGO_DEBUG=1)")
	}
	db, err := base.Connect(ctx, cfg.DatabaseURL, 2)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer db.Close()
	if err := schema.Migrate(ctx, db); err != nil {
		return err
	}
	keys, err := fernet.Parse(cfg.EncryptionKey)
	if err != nil {
		return fmt.Errorf("FIELD_ENCRYPTION_KEY: %w", err)
	}
	d := &api.Demo{DB: db, Ring: &keyring.Ring{DB: db, Master: keys}}
	file := os.Getenv("SYLD_DEMO_FILE")
	if file == "" {
		file = ".demo-accounts.json"
	}
	if len(args) == 1 && args[0] == "remove" {
		n, err := d.Remove(ctx)
		if err == nil {
			_ = os.Remove(file)
			fmt.Printf("Removed %d demo providers.\n", n)
		}
		return err
	}
	if len(args) != 0 {
		return errors.New("usage: syld demo [remove]")
	}
	accounts, err := d.Seed(ctx)
	if err != nil {
		return err
	}
	out, err := api.DemoJSON(accounts)
	if err != nil {
		return err
	}
	if err := os.WriteFile(file, out, 0o600); err != nil {
		return err
	}
	fmt.Printf("Demo providers are ready. Sign-ins and voucher codes: %s\n", file)
	return nil
}
