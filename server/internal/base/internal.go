package base

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
)

// InternalToken is what Django sends to syld's internal port: derived from the secret both sides already have, so
// there's no new secret to manage. The port is only reachable inside the Docker network; this is a second lock.
func InternalToken(secret string) string {
	sum := sha256.Sum256([]byte("syltech-live:" + secret))
	return hex.EncodeToString(sum[:])
}

// Internal lets a request through only with the token.
func Internal(token string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Syltech-Token")), []byte(token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}
