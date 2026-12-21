// Package base holds what every part of syld shares: settings, the database pool and the background runner.
package base

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	DatabaseURL   string
	EncryptionKey string // FIELD_ENCRYPTION_KEY: Django's Fernet master key(s)

	WGPrivateKey string
	WGSubnet     string
	WGPort       int
	OVPNSubnet   string
	OVPNPort     int
	OVPNDir      string

	SiteURL          string // where people open Syltech (SITE_URL, else PUBLIC_BASE_URL)
	WGPublicEndpoint string // host:port routers dial
	AllowDirect      bool   // ROUTER_ALLOW_DIRECT_CONNECTIONS (on in development): routers reached without the tunnel
	SetupBase        string // SETUP_BASE_URL, else PUBLIC_BASE_URL: where routers download their setup script

	SecretKey string // DJANGO_SECRET_KEY: signs invitation and reset links (the name is kept so .env files stay as they are)

	SMTPHost, SMTPUser, SMTPPassword, MailFrom string // EMAIL_*: any provider's SMTP; no host = emails only logged
	SMTPPort                                   int
	SMTPStartTLS                               bool
	Debug                                      bool     // DJANGO_DEBUG: development (demo SMS provider)
	Hold                                       bool     // SYLD_OUTBOX=hold: send no SMS or email at all (the test server)
	AlertEmails                                []string // SYLD_ALERT_EMAILS: more addresses for server alerts (comma-separated)
	Version                                    string   // SYLD_VERSION: the image's git commit (set by the deploy)

	PublicURL                                                    string   // PUBLIC_BASE_URL: where payment providers send their callbacks
	APIAddr                                                      string   // the public API (Caddy sends the moved endpoint groups here)
	SigningKey                                                   string   // JWT_SIGNING_KEY, else DJANGO_SECRET_KEY
	TrustedOrigins                                               []string // DJANGO_CSRF_TRUSTED_ORIGINS
	AccessTTL, RefreshTTL, PlatformAccessTTL, PlatformRefreshTTL time.Duration
}

func seconds(k string, def int) time.Duration { return time.Duration(envInt(k, def)) * time.Second }

func list(k, def string) []string {
	var out []string
	for _, v := range strings.Split(env(k, def), ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func envBool(k string, def bool) bool {
	switch strings.ToLower(os.Getenv(k)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return def
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return n
	}
	return def
}

// Load reads the same .env the Django services use. syld talks to Postgres directly (DATABASE_URL, or built
// from POSTGRES_*): one process with one small pool needs no pgbouncer.
func Load() Config {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		u := url.URL{Scheme: "postgres", Host: fmt.Sprintf("%s:%s", env("PGHOST", "postgres"), env("PGPORT", "5432")),
			User: url.UserPassword(env("POSTGRES_USER", "syltech"), os.Getenv("POSTGRES_PASSWORD")),
			Path: "/" + env("POSTGRES_DB", "syltech"), RawQuery: "sslmode=disable"}
		dsn = u.String()
	}
	return Config{
		DatabaseURL:   dsn,
		EncryptionKey: os.Getenv("FIELD_ENCRYPTION_KEY"),
		WGPrivateKey:  os.Getenv("WG_SERVER_PRIVATE_KEY"),
		WGSubnet:      env("WG_VPN_SUBNET", "10.66.0.0/16"),
		WGPort:        envInt("WG_LISTEN_PORT", 51820),
		OVPNSubnet:    env("OVPN_SUBNET", "10.67.0.0/16"),
		OVPNPort:      envInt("OVPN_PORT", 1194),
		OVPNDir:       env("OVPN_RUN_DIR", "/run/syltech-ovpn"),

		SiteURL:          env("SITE_URL", os.Getenv("PUBLIC_BASE_URL")),
		WGPublicEndpoint: env("WG_PUBLIC_ENDPOINT", "10.231.0.10:51820"),
		SecretKey:        os.Getenv("DJANGO_SECRET_KEY"),

		SMTPHost:     os.Getenv("EMAIL_HOST"),
		SMTPPort:     envInt("EMAIL_PORT", 587),
		SMTPUser:     os.Getenv("EMAIL_HOST_USER"),
		SMTPPassword: os.Getenv("EMAIL_HOST_PASSWORD"),
		SMTPStartTLS: envBool("EMAIL_USE_TLS", true),
		MailFrom:     env("DEFAULT_FROM_EMAIL", "Syltech <no-reply@syltech.co.ke>"),
		Debug:        envBool("DJANGO_DEBUG", false),
		Hold:         strings.EqualFold(os.Getenv("SYLD_OUTBOX"), "hold"),
		AlertEmails:  strings.FieldsFunc(os.Getenv("SYLD_ALERT_EMAILS"), func(r rune) bool { return r == ',' || r == ' ' }),
		Version:      os.Getenv("SYLD_VERSION"),

		PublicURL:          env("PUBLIC_BASE_URL", "https://example.invalid"),
		SetupBase:          env("SETUP_BASE_URL", env("PUBLIC_BASE_URL", "https://example.invalid")),
		AllowDirect:        envBool("ROUTER_ALLOW_DIRECT_CONNECTIONS", envBool("DJANGO_DEBUG", false)),
		APIAddr:            env("SYLD_API_ADDR", ":8091"),
		SigningKey:         env("JWT_SIGNING_KEY", os.Getenv("DJANGO_SECRET_KEY")),
		TrustedOrigins:     list("DJANGO_CSRF_TRUSTED_ORIGINS", "http://localhost:8088"),
		AccessTTL:          seconds("JWT_ACCESS_TTL_SECONDS", 900),
		RefreshTTL:         seconds("JWT_REFRESH_TTL_SECONDS", 14*24*3600),
		PlatformAccessTTL:  seconds("PLATFORM_ACCESS_TTL_SECONDS", 600),
		PlatformRefreshTTL: seconds("PLATFORM_REFRESH_TTL_SECONDS", 8*3600),
	}
}
