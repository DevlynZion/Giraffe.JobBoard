package api

import (
	"net/http"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func TestProtectedRouteOutsideTheAPIAnswersItsOwnErrors(t *testing.T) {
	var failures []contract.Code
	h, err := NewHandler(quietLogger(), Deps{}, func(r *Router) {
		r.Handle(Route{
			Method: http.MethodPost, Pattern: "/page", Protected: true,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }),
			Fail: func(w http.ResponseWriter, _ *http.Request, err error) {
				failures = append(failures, contract.CodeOf(err))
				w.WriteHeader(http.StatusTeapot)
			},
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	h.authn = headerAuthenticator{}
	signedIn := map[string]string{testAccountHeader: "1"}
	if rec := do(t, h, http.MethodPost, "/page", nil, nil); rec.Code != http.StatusTeapot {
		t.Errorf("signed out: status %d", rec.Code)
	}
	if rec := do(t, h, http.MethodPost, "/page", nil, signedIn); rec.Code != http.StatusTeapot {
		t.Errorf("no request key: status %d", rec.Code)
	}
	if len(failures) != 2 || failures[0] != contract.IdentityNotResolved || failures[1] != contract.InvalidInput {
		t.Errorf("failures = %v", failures)
	}
	signedIn[HeaderIdempotencyKey] = "k"
	if rec := do(t, h, http.MethodPost, "/page", nil, signedIn); rec.Code != http.StatusNoContent {
		t.Errorf("signed in: status %d", rec.Code)
	}
}
