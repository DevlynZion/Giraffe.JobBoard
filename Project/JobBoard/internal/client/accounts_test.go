package client

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func TestWhoAmI(t *testing.T) {
	f := newFakeInstance(t, answer(http.StatusOK, `{"data":{"account":"claude@x","kind":"agent","boards":["GJ"],"worktree_uid":"w_1","token_id":4}}`))
	c, _ := newTestClient(t, f.URL)
	me, err := c.WhoAmI(context.Background())
	if err != nil || me.Account != "claude@x" || me.Kind != "agent" || len(me.Boards) != 1 || me.WorktreeUID != "w_1" || me.TokenID != 4 {
		t.Fatalf("identity = %+v, %v", me, err)
	}
	if got := f.expect(t, 1)[0]; got.method != http.MethodGet || got.target != "/api/v1/whoami" {
		t.Errorf("request = %s %s", got.method, got.target)
	}
}

func TestEnrollSendsNoToken(t *testing.T) {
	f := newFakeInstance(t, answer(http.StatusCreated, `{"data":{"account":"claude@x","worktree_uid":"w_1","token":"jbt_new"},"acted_as":"claude@x"}`))
	c, _ := newTestClient(t, f.URL)
	got, err := c.Enroll(context.Background(), Enrollment{Credential: "jbe_1", ProductKey: "claude", WorktreeFolder: "x"})
	if err != nil || got != (Enrolled{Account: "claude@x", WorktreeUID: "w_1", Token: "jbt_new"}) {
		t.Fatalf("enrolled = %+v, %v", got, err)
	}
	req := f.expect(t, 1)[0]
	if req.method != http.MethodPost || req.target != "/api/v1/enroll" || req.body != `{"credential":"jbe_1","product_key":"claude","worktree_folder":"x"}` {
		t.Errorf("request = %s %s %s", req.method, req.target, req.body)
	}
	if req.header.Get(HeaderAuthorization) != "" || req.header.Get(HeaderTokenSource) != "" || req.header.Get(HeaderIdempotencyKey) == "" {
		t.Errorf("headers = %v", req.header)
	}
}

func TestEnrollErrorsHoldNoCredential(t *testing.T) {
	f := newFakeInstance(t, dropConnection)
	c, _ := newTestClient(t, f.URL)
	_, err := c.Enroll(context.Background(), Enrollment{Credential: "jbe_1", WorktreeFolder: "x"})
	wantCode(t, err, contract.OutcomeUnknown)
	if strings.Contains(err.Error(), "jbe_1") {
		t.Errorf("the error shows the credential: %v", err)
	}
}

func TestDisabledAccountIsReplacedOnce(t *testing.T) {
	disabled := refuse(contract.AccountDisabled)
	done := answer(http.StatusOK, ticketAnswer)
	failed := errors.New("no")
	for _, tc := range []struct {
		name   string
		steps  []http.HandlerFunc
		token  string
		err    error
		renews int
		tokens []string
		code   contract.Code
	}{
		{"replaced", []http.HandlerFunc{disabled, done}, "jbt_new", nil, 1, []string{"jbt_test", "jbt_new"}, contract.OK},
		{"the new one is disabled too", []http.HandlerFunc{disabled}, "jbt_new", nil, 1, []string{"jbt_test", "jbt_new"}, contract.AccountDisabled},
		{"no replacement", []http.HandlerFunc{disabled}, "", nil, 1, []string{"jbt_test"}, contract.AccountDisabled},
		{"replacing fails", []http.HandlerFunc{disabled}, "", failed, 1, []string{"jbt_test"}, contract.Internal},
		{"replacing is refused", []http.HandlerFunc{disabled}, "", &Error{Code: contract.NotEnrolled, Message: "expired", RequestKey: "enroll-key"}, 1, []string{"jbt_test"}, contract.NotEnrolled},
		{"unusable replacement", []http.HandlerFunc{disabled}, "a b", nil, 1, []string{"jbt_test"}, contract.InvalidInput},
		{"another refusal", []http.HandlerFunc{refuse(contract.IdentityNotResolved)}, "jbt_new", nil, 0, []string{"jbt_test"}, contract.IdentityNotResolved},
		{"the write may be done", []http.HandlerFunc{dropConnection, disabled}, "jbt_new", nil, 0, []string{"jbt_test", "jbt_test"}, contract.OutcomeUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeInstance(t, tc.steps...)
			c, _ := newTestClient(t, f.URL)
			renews := 0
			c.renew = func(context.Context) (string, error) {
				renews++
				return tc.token, tc.err
			}
			_, err := createOne(c)
			if contract.CodeOf(err) != tc.code || tc.err == failed && !errors.Is(err, failed) {
				t.Errorf("err = %v, want %s", err, tc.code)
			}
			if renews != tc.renews {
				t.Errorf("renewed %d times, want %d", renews, tc.renews)
			}
			seen := f.expect(t, len(tc.tokens))
			var e *Error
			if errors.As(err, &e) && e.RequestKey != seen[0].header.Get(HeaderIdempotencyKey) {
				t.Errorf("the error has request key %q, not the one of the write", e.RequestKey)
			}
			for i, token := range tc.tokens {
				if got := seen[i].header.Get(HeaderAuthorization); got != "Bearer "+token {
					t.Errorf("request %d used %q, want %q", i, got, token)
				}
				if seen[i].header.Get(HeaderIdempotencyKey) != seen[0].header.Get(HeaderIdempotencyKey) {
					t.Errorf("request %d has another request key", i)
				}
			}
		})
	}
}

func TestDisabledAccountStandsWithoutRenewal(t *testing.T) {
	f := newFakeInstance(t, refuse(contract.AccountDisabled))
	c, _ := newTestClient(t, f.URL)
	_, err := createOne(c)
	wantCode(t, err, contract.AccountDisabled)
	f.expect(t, 1)
}
