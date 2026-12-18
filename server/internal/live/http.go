package live

import (
	"encoding/json"
	"net/http"
)

// ServeHTTP answers GET /live?router=<id>&router=<id>: {router id: state} for the fresh ones.
func (c *Collector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ids := r.URL.Query()["router"]
	if len(ids) > 500 {
		ids = ids[:500]
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(c.States(ids))
}
