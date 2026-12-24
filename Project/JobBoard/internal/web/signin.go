package web

import (
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
)

const signInPath = "/sign-in"

func init() {
	register(func(s *Site, r *api.Router) {
		r.PublicGet(signInPath, func(w http.ResponseWriter, req *http.Request) {
			if err := s.pages.write(w, http.StatusOK, "sign_in", layoutTemplate, view{Title: "Sign in"}); err != nil {
				s.fail(w, req, err)
			}
		})
	})
}
