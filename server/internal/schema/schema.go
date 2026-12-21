// Package schema owns the database's tables: numbered SQL files built into the binary, applied in order, each in
// its own transaction, and recorded in syld_migrations. 0001 is the schema as Django's migrations left it; a
// database Django made is adopted as it stands, after checking it has exactly those migrations.
package schema

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed sql/*.sql
var files embed.FS

//go:embed django.txt
var djangoMigrations string

// lockID keeps two syld processes from migrating at once (any constant both agree on).
const lockID = 7_311_058_406

// Migrate brings the database up to date. It is safe to run on every start: applied files are skipped.
func Migrate(ctx context.Context, db *pgxpool.Pool) error {
	conn, err := db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, lockID); err != nil {
		return err
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, lockID) //nolint:errcheck
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS syld_migrations (
		version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	done := map[string]bool{}
	rows, err := conn.Query(ctx, `SELECT version FROM syld_migrations`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return err
		}
		done[v] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(done) == 0 {
		adopted, err := adoptDjango(ctx, conn.Conn())
		if err != nil {
			return err
		}
		if adopted {
			done["0001"] = true
		}
	}
	names, err := fs.Glob(files, "sql/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		version, _, _ := strings.Cut(strings.TrimPrefix(name, "sql/"), "_")
		if done[version] {
			continue
		}
		body, err := files.ReadFile(name)
		if err != nil {
			return err
		}
		// a file is statements only (no arguments), so it runs as one script, all or nothing
		if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(body)); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO syld_migrations (version) VALUES ($1)`, version)
			return err
		}); err != nil {
			return fmt.Errorf("schema %s: %w", name, err)
		}
		slog.Info("schema updated", "file", strings.TrimPrefix(name, "sql/"))
	}
	return nil
}

// adoptDjango records 0001 as applied on a database Django made, but only one with exactly the migrations 0001
// was made from: a database behind (or ahead) needs Django's migrate first, and starting anyway could run on a
// schema 0001 doesn't describe. An empty database is not adopted (0001 creates everything).
func adoptDjango(ctx context.Context, conn *pgx.Conn) (bool, error) {
	var hasUsers, hasHistory bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass('public.accounts_user') IS NOT NULL,
		to_regclass('public.django_migrations') IS NOT NULL`).Scan(&hasUsers, &hasHistory); err != nil {
		return false, err
	}
	if !hasUsers {
		return false, nil
	}
	if !hasHistory {
		return false, fmt.Errorf("the database has Syltech's tables but neither syld's nor Django's migration history")
	}
	want := map[string]bool{}
	for _, m := range strings.Fields(djangoMigrations) {
		want[m] = true
	}
	rows, err := conn.Query(ctx, `SELECT app || '.' || name FROM django_migrations`)
	if err != nil {
		return false, err
	}
	var extra []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return false, err
		}
		if want[m] {
			delete(want, m)
		} else {
			extra = append(extra, m)
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	if len(want) > 0 || len(extra) > 0 {
		var missing []string
		for m := range want {
			missing = append(missing, m)
		}
		sort.Strings(missing)
		return false, fmt.Errorf("Django's migrations don't match the schema syld starts from: missing %v, unknown %v "+
			"(run the last Django migrate on this database first)", missing, extra)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO syld_migrations (version) VALUES ('0001')`); err != nil {
		return false, err
	}
	slog.Info("schema: adopted the database Django made")
	return true, nil
}
