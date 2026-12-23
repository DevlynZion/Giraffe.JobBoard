package api

import (
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
)

func init() {
	Register(func(r *Router) {
		r.Get("/healthz", healthzHandler(r.Deps()))
	})
}

type healthView struct {
	Status  string   `json:"status"`
	Reasons []string `json:"reasons,omitempty"`
}

func viewHealth(h metrics.Health) healthView {
	return healthView{Status: h.Status, Reasons: h.Reasons}
}

func healthzHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		health := metrics.Health{Status: metrics.StatusOK}
		if deps.Metrics != nil {
			health = deps.Metrics.Health(r.Context())
		}
		writeJSON(w, http.StatusOK, viewHealth(health))
	}
}
