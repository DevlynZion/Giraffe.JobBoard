package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
)

const repositoryAnswer = `{"id":77,"name":"New","owner":{"login":"Zoo"},"default_branch":"trunk"}`

func TestRepositoryFollowsARenameWithTheInstallationToken(t *testing.T) {
	f := newFixture(t)
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/zoo/old" {
			http.Redirect(w, r, "/repositories/77", http.StatusMovedPermanently)
			return
		}
		answerWith(http.StatusOK, repositoryAnswer)(w, r)
	}
	got, err := f.client.Repository(context.Background(), "zoo", "old")
	if err != nil || got != (Repository{ID: 77, Owner: "Zoo", Name: "New", DefaultBranch: "trunk"}) {
		t.Fatalf("Repository = %+v, %v", got, err)
	}
	if len(f.calls) != 2 || f.calls[1].URL.Path != "/repositories/77" || f.lastBearer() != "ghs_token1" {
		t.Errorf("%d calls, last with %q", len(f.calls), f.lastBearer())
	}
}

func TestRepositoryRefusesAnIncompleteAnswer(t *testing.T) {
	f := newFixture(t)
	for _, body := range []string{`{}`, `{"id":77,"name":"New","owner":{"login":"Zoo"}}`, `{"name":"New","owner":{"login":"Zoo"},"default_branch":"trunk"}`, `<html>`} {
		f.respond = answerWith(http.StatusOK, body)
		if got, err := f.client.Repository(context.Background(), "zoo", "new"); !errors.Is(err, ErrBadAnswer) {
			t.Errorf("%s gives %+v, %v", body, got, err)
		}
	}
}

func TestAnAnswerThatCannotBeReadIsABadAnswer(t *testing.T) {
	cutOff := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = io.WriteString(w, repositoryAnswer)
	}
	tooLarge := func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, maxBody+1))
	}
	for name, tc := range map[string]struct{ mint, respond http.HandlerFunc }{
		"cut off":            {nil, cutOff},
		"too large":          {nil, tooLarge},
		"token cut off":      {cutOff, nil},
		"no token in answer": {answerWith(http.StatusCreated, "{}"), nil},
	} {
		f := newFixture(t)
		f.mint, f.respond = tc.mint, tc.respond
		if _, err := f.client.Repository(context.Background(), "zoo", "new"); !errors.Is(err, ErrBadAnswer) {
			t.Errorf("%s: %v", name, err)
		}
	}
	f := newFixture(t)
	f.sourceErr = errors.New("disk full")
	if _, err := f.client.Repository(context.Background(), "zoo", "new"); err == nil || errors.Is(err, ErrBadAnswer) {
		t.Errorf("a local failure: %v", err)
	}
}

func TestARefusedAppIsToldFromAMissingRepository(t *testing.T) {
	f := newFixture(t)
	f.respond = answerWith(http.StatusNotFound, `{"message":"Not Found"}`)
	if _, err := f.client.Repository(context.Background(), "zoo", "new"); err == nil || errors.Is(err, ErrAppRefused) {
		t.Errorf("missing repository: %v", err)
	}
	for status, want := range map[int]bool{http.StatusNotFound: true, http.StatusUnauthorized: true, http.StatusBadGateway: false} {
		refused := newFixture(t)
		refused.mint = answerWith(status, `{"message":"no"}`)
		if _, err := refused.client.Repository(context.Background(), "zoo", "new"); err == nil || errors.Is(err, ErrAppRefused) != want {
			t.Errorf("status %d for the App: %v", status, err)
		}
	}
}
