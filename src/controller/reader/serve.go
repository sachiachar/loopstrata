package reader

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"loopstrata.org/controller/checks"
)

// AtOnce is the documents read at the same time, for all Orgs, by one replica of the reader. The platform reads the number of replicas times AtOnce.
// docs/CONTROLLER.md#settings.
const AtOnce = 5

// Path is where the reader answers a Question, with a POST.
const Path = "/openapi"

// Handler answers the controller: a Question in, an Answer out. When AtOnce reads are under way, it answers 503 at once. Only the controller
// can reach it: the NetworkPolicy in deployment.yaml lets nothing else in.
func (r *Reader) Handler(log *slog.Logger) http.Handler {
	slots := make(chan struct{}, AtOnce)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("POST "+Path, func(w http.ResponseWriter, req *http.Request) {
		var q Question
		d := json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10))
		d.DisallowUnknownFields()
		if err := d.Decode(&q); err != nil {
			http.Error(w, "not a question", http.StatusBadRequest)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		a := r.Read(req.Context(), q)
		// What was asked, and what came of it. Never what answered there: only the scheme, the host and the port of the address.
		log.Info("read", "org", q.Org, "address", checks.Shown(q.Address), "found", len(a.Found), "bytes", len(a.Document), "refused", a.Refused, "why", a.Why, "unread", a.Unread)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(a)
	})
	return mux
}
