package schema

import (
	"context"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Builds the whole schema in an empty database (made for the test, then dropped), runs it twice (nothing
// happens the second time), and checks the seeded rows and 0002's changes.
func TestFreshDatabase(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	const name = "syld_schema_test"
	_, _ = admin.Exec(ctx, `DROP DATABASE IF EXISTS `+name)
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`) //nolint:errcheck
	i := strings.LastIndex(url, "/")
	q := strings.Index(url[i:], "?")
	fresh := url[:i+1] + name
	if q >= 0 {
		fresh += url[i+q:]
	}
	db, err := pgxpool.New(ctx, fresh)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for range 2 {
		if err := Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	var tiers, faqs, versions int
	var django, like, needs bool
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM tenancy_tier), (SELECT count(*) FROM content_faq),
		(SELECT count(*) FROM syld_migrations), to_regclass('django_migrations') IS NOT NULL,
		to_regclass('tenancy_isp_slug_3f83c392_like') IS NOT NULL, to_regclass('mpesatx_needs_customer_idx') IS NOT NULL`).
		Scan(&tiers, &faqs, &versions, &django, &like, &needs); err != nil {
		t.Fatal(err)
	}
	embedded, _ := fs.Glob(files, "sql/*.sql")
	if tiers != 1 || faqs != 8 || versions != len(embedded) || django || like || !needs {
		t.Fatalf("tiers=%d faqs=%d versions=%d django=%v like=%v needs=%v", tiers, faqs, versions, django, like, needs)
	}
	// a fresh schema's search path still works for unqualified names (the dump's set_config was left out)
	if _, err := db.Exec(ctx, `SELECT count(*) FROM accounts_user`); err != nil {
		t.Fatal(err)
	}
}

// Adopts a database Django made (ADOPT_DATABASE_URL: a throwaway one, as 0002 drops Django's tables), then a second
// start does nothing. A database whose Django history doesn't match is refused before anything changes.
func TestAdoptDjango(t *testing.T) {
	url := os.Getenv("ADOPT_DATABASE_URL")
	if url == "" {
		t.Skip("ADOPT_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(ctx, `INSERT INTO django_migrations (app, name, applied) VALUES ('x', 'unknown', now())`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, db); err == nil || !strings.Contains(err.Error(), "x.unknown") {
		t.Fatalf("a different history must be refused: %v", err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM django_migrations WHERE app = 'x'`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	var versions []string
	rows, _ := db.Query(ctx, `SELECT version FROM syld_migrations ORDER BY 1`)
	for rows.Next() {
		var v string
		_ = rows.Scan(&v)
		versions = append(versions, v)
	}
	var django bool
	_ = db.QueryRow(ctx, `SELECT to_regclass('django_session') IS NOT NULL`).Scan(&django)
	if strings.Join(versions, ",") != "0001,0002" || django {
		t.Fatalf("versions=%v django tables left=%v", versions, django)
	}
}
