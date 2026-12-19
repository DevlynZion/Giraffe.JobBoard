package api

import "net/http"

func init() {
	Register(func(r *Router) {
		r.Get("/healthz", handleHealthz)
	})
}

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
