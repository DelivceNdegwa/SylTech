package live

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
)

// Token is what Django sends to read the live picture: derived from the secret both sides already have, so no new
// secret to manage. The port is only reachable inside the Docker network; this is a second lock.
func Token(secret string) string {
	sum := sha256.Sum256([]byte("syltech-live:" + secret))
	return hex.EncodeToString(sum[:])
}

// Handler serves GET /live?router=<id>&router=<id>: {router id: state} for the fresh ones.
func (c *Collector) Handler(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /live", func(w http.ResponseWriter, r *http.Request) {
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Syltech-Token")), []byte(token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		ids := r.URL.Query()["router"]
		if len(ids) > 500 {
			ids = ids[:500]
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(c.States(ids))
	})
	return mux
}
