package api

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// CreatePlatformAccount makes one of the two accounts a new server starts with (`syld account`, run by the first
// deploy): a super admin of the platform console, or the hidden root account (root: a superuser never listed in
// the console, that nobody can delete, switch off or demote). It does nothing if the email is already taken.
func CreatePlatformAccount(ctx context.Context, db *pgxpool.Pool, email, name, password string, root bool) (bool, error) {
	hash, err := HashPassword(password)
	if err != nil {
		return false, err
	}
	// both are super admins; root is also a superuser (as Django's create_superuser made it)
	tag, err := db.Exec(ctx, `INSERT INTO accounts_user (id, password, is_superuser, email, full_name, phone, is_active,
		is_staff, is_platform_admin, date_joined, token_version, tour, platform_role)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, '', true, $2, true, now(), 0, '{}', 'super_admin')
		ON CONFLICT DO NOTHING`, hash, root, strings.ToLower(strings.TrimSpace(email)), name)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
