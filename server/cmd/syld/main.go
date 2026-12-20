// syld is Syltech's server in one binary. Roles so far:
//
//	syld gateway   the router tunnel hubs (WireGuard + OpenVPN), router status, health checks, hotspot and
//	               PPPoE setup, packages and subscribers on routers, the live picture of who is online, and
//	               the messages (email, SMS, broadcasts), customer expiry, outage alerts, invoices and trials
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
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
	"syltech/internal/subscribers"
	"syltech/internal/tunnel"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: syld gateway")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch os.Args[1] {
	case "gateway":
		err = gateway(ctx, base.Load())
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
	hub.Up = func(id string) {
		go func() {
			if out, err := rs.Verify(ctx, id); err != nil {
				slog.Warn("verify failed", "router", id, "err", err)
			} else {
				slog.Info("router verified", "router", id, "result", out)
			}
		}()
	}

	go base.Every(ctx, "router-health", time.Minute, rs.Health)
	// hotspot/PPPoE setups marked pending (by verify or the router page) start within a few seconds
	go base.Every(ctx, "router-setup", 3*time.Second, rs.Setups)
	// packages and subscribers reach a router within seconds of a change (packages_changed_at is the queue)
	go base.Every(ctx, "package-sync", 2*time.Second, rs.PackageSyncs)
	// who's online on every router, once a minute; the dashboard reads it from memory over the internal port
	lv := &live.Collector{DB: db, Routers: rs}
	// Django's way in (until the API is in Go): the live picture, and the router jobs it starts
	mux := http.NewServeMux()
	mux.Handle("GET /live", lv)
	mux.Handle("POST /run", routers.Runner{Routers: rs, Ctx: ctx, Others: map[string]routers.Job{
		"apps.security.rotate_now": rotateNow(rs.Ring),
	}})
	srv := &http.Server{Addr: cfg.LiveAddr, Handler: base.Internal(base.InternalToken(cfg.SecretKey), mux), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("live endpoint failed", "err", err)
		}
	}()
	go func() { <-ctx.Done(); _ = srv.Close() }()

	// the public API: Caddy sends each endpoint group here once it has moved from Django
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
	apiHandler.Routers = rs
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

// rotateNow: an admin's "rotate now" (args: ISP id or null, all owners, the admin's id).
func rotateNow(ring *keyring.Ring) routers.Job {
	return func(args []json.RawMessage) (func(context.Context) error, error) {
		var isp, actor *string
		var all bool
		for i, into := range []any{&isp, &all, &actor} {
			if i < len(args) {
				if err := json.Unmarshal(args[i], into); err != nil {
					return nil, fmt.Errorf("rotate_now: argument %d: %w", i, err)
				}
			}
		}
		if !all && isp == nil {
			return nil, errors.New("rotate_now: an ISP or all owners")
		}
		return func(ctx context.Context) error {
			if all {
				done, failed, err := ring.RotateAll(ctx, "manual", actor)
				slog.Info("key rotation", "rotated", done, "failed", failed)
				return err
			}
			_, err := ring.RotateOwner(ctx, isp, "manual", actor)
			return err
		}, nil
	}
}

// hubPublicKey is the WireGuard hub's public key, which routers' scripts carry ("" without a hub key).
func hubPublicKey(private string) string {
	k, err := wgtypes.ParseKey(strings.TrimSpace(private))
	if err != nil {
		return ""
	}
	return k.PublicKey().String()
}
