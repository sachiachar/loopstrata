package state

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"loopstrata.org/proxy/sandboxes"
)

// Handler answers GET /state, for the controller only. Whoever else asks gets the same answer for every path.
func Handler(replica string, caller *Caller, now func() sandboxes.State, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(struct {
			Replica string `json:"replica"`
			sandboxes.State
		}{replica, now()})
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if why := caller.Is(r); why != "" {
			log.Warn("somebody else than the controller asked at its address", "why", why)
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "NotSignedIn", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
