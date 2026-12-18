// Package keyring reads secrets Django stored with per-ISP envelope keys (apps/security/keyring.py).
//
// A secret is "k1:<data key id>:<Fernet token>"; the data key is stored wrapped by the master key. Unwrapped data
// keys stay in memory for at most 30 minutes, so a destroyed key stops working everywhere within that window.
// Tokens without the prefix are older ones encrypted directly with the master key.
package keyring

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/fernet"
)

const cacheFor = 30 * time.Minute

// ErrUnavailable: the data key was destroyed (or never existed), so the secret can't be read any more.
var ErrUnavailable = errors.New("data key unavailable")

type Ring struct {
	DB     *pgxpool.Pool
	Master fernet.Keys

	mu    sync.Mutex
	cache map[int64]entry
}

type entry struct {
	key   fernet.Keys
	until time.Time
}

func (r *Ring) dataKey(ctx context.Context, id int64) (fernet.Keys, error) {
	r.mu.Lock()
	if e, ok := r.cache[id]; ok && time.Now().Before(e.until) {
		r.mu.Unlock()
		return e.key, nil
	}
	r.mu.Unlock()
	var status, wrapped string
	err := r.DB.QueryRow(ctx, `SELECT status, wrapped FROM security_datakey WHERE id = $1`, id).Scan(&status, &wrapped)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: key %d doesn't exist", ErrUnavailable, id)
	}
	if err != nil {
		return nil, err
	}
	if status == "destroyed" || wrapped == "" {
		return nil, fmt.Errorf("%w: key %d was destroyed", ErrUnavailable, id)
	}
	raw, err := r.Master.Decrypt(wrapped)
	if err != nil {
		return nil, err
	}
	k, err := fernet.Parse(raw)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if r.cache == nil {
		r.cache = map[int64]entry{}
	}
	r.cache[id] = entry{k, time.Now().Add(cacheFor)}
	r.mu.Unlock()
	return k, nil
}

// Decrypt opens a secret stored by Django ("" stays "").
func (r *Ring) Decrypt(ctx context.Context, token string) (string, error) {
	if token == "" {
		return "", nil
	}
	rest, ok := strings.CutPrefix(token, "k1:")
	if !ok {
		return r.Master.Decrypt(token)
	}
	idText, tok, ok := strings.Cut(rest, ":")
	id, err := strconv.ParseInt(idText, 10, 64)
	if !ok || err != nil {
		return "", fmt.Errorf("%w: malformed secret", ErrUnavailable)
	}
	k, err := r.dataKey(ctx, id)
	if err != nil {
		return "", err
	}
	out, err := k.Decrypt(tok)
	if err != nil {
		return "", fmt.Errorf("%w: secret doesn't match its key", ErrUnavailable)
	}
	return out, nil
}
