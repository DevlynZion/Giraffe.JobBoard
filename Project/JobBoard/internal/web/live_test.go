package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func TestLiveBoardStartsAtTheCurrentSequenceNumber(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for range 3 {
		_, err := f.pipeline.Do(ctx, write.Meta{}, func(w *write.W) (write.Result, error) {
			return write.Result{}, w.Event(1, write.EntityTicket, 10, map[string]any{"title": "x"})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	alice := auth.Principal{AccountID: 1}
	for _, c := range []struct {
		sel  events.Selector
		want live
	}{
		{events.Selector{}, live{Stream: "/api/v1/boards/GJ/events", Seq: 3}},
		{events.Selector{Ticket: "GJ-42"}, live{Stream: "/api/v1/boards/GJ/events?ticket=GJ-42", Seq: 3}},
	} {
		got, err := f.site.liveBoard(ctx, alice, "GJ", c.sel)
		if err != nil || *got != c.want {
			t.Errorf("liveBoard(%+v) = %+v, %v, want %+v", c.sel, got, err, c.want)
		}
	}
	if _, err := f.site.liveBoard(ctx, auth.Principal{AccountID: 2}, "GJ", events.Selector{}); contract.CodeOf(err) != contract.NotFound {
		t.Errorf("not a member: %v", err)
	}
}

func TestLayoutNamesTheStream(t *testing.T) {
	site, err := New()
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	v := view{Title: "Board", Live: &live{Stream: "/api/v1/boards/GJ/events?epic=GJ-E1", Seq: 7}}
	if err := site.pages.write(rec, 200, "home", layoutTemplate, v); err != nil {
		t.Fatal(err)
	}
	if want := `<body data-live-stream="/api/v1/boards/GJ/events?epic=GJ-E1" data-live-seq="7">`; !strings.Contains(rec.Body.String(), want) {
		t.Errorf("layout lacks %q:\n%s", want, rec.Body.String())
	}
}
