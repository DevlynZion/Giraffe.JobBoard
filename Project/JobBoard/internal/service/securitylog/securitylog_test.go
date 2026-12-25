package securitylog

import (
	"context"
	"encoding/base64"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var (
	alice = auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull}
	base  = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
)

func setup(t *testing.T, events ...store.SecurityEvent) (*Service, func(...store.SecurityEvent)) {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	add := func(events ...store.SecurityEvent) {
		t.Helper()
		err := st.SecurityWrite(context.Background(), func(sec *store.Security) error {
			for _, ev := range events {
				if err := sec.AppendEvent(context.Background(), ev); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	add(events...)
	return New(st), add
}

func list(t *testing.T, s *Service, f Filter, p ticket.Page) ([]int64, string) {
	t.Helper()
	got, err := s.List(context.Background(), alice, f, p)
	if err != nil {
		t.Fatalf("List(%+v, %+v): %v", f, p, err)
	}
	ids := make([]int64, 0, len(got.Entries))
	for _, e := range got.Entries {
		ids = append(ids, e.ID)
	}
	return ids, got.NextCursor
}

func TestOnlyHumansWithAdministrativeScopeRead(t *testing.T) {
	s, _ := setup(t)
	for name, c := range map[string]struct {
		p    auth.Principal
		want contract.Code
	}{
		"human":                              {alice, contract.OK},
		"agent":                              {auth.Principal{AccountID: 2, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}, contract.Forbidden},
		"human without administrative scope": {auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeNoAdmin}, contract.Forbidden},
		"nobody":                             {auth.Principal{}, contract.IdentityNotResolved},
	} {
		if _, err := s.List(context.Background(), c.p, Filter{}, ticket.Page{}); contract.CodeOf(err) != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
}

func TestFilters(t *testing.T) {
	s, _ := setup(t,
		store.SecurityEvent{At: base, Event: "signin.ok", AccountName: "alice"},
		store.SecurityEvent{At: base.Add(time.Second), Event: "takeover", AccountName: "alice", BoardKey: "GJ"},
		store.SecurityEvent{At: base.Add(2 * time.Second), Event: "takeover", AccountName: "bob", BoardKey: "GJ"},
		store.SecurityEvent{At: base.Add(3 * time.Second), Event: "redact", AccountName: "bob", BoardKey: "OPS"},
		store.SecurityEvent{At: base.Add(4 * time.Second), Event: "signin.fail"},
	)
	for name, c := range map[string]struct {
		filter Filter
		want   []int64
	}{
		"none":                {Filter{}, []int64{5, 4, 3, 2, 1}},
		"event":               {Filter{Event: "takeover"}, []int64{3, 2}},
		"event is exact":      {Filter{Event: "signin"}, []int64{}},
		"account":             {Filter{Account: "alice"}, []int64{2, 1}},
		"account is exact":    {Filter{Account: "Alice"}, []int64{}},
		"board, any case":     {Filter{Board: " gj "}, []int64{3, 2}},
		"since is inclusive":  {Filter{Since: "2026-06-01T12:00:03Z"}, []int64{5, 4}},
		"since, another zone": {Filter{Since: "2026-06-01T14:00:03+02:00"}, []int64{5, 4}},
		"since the future":    {Filter{Since: "2999-01-01T00:00:00Z"}, []int64{}},
		"all together":        {Filter{Event: "takeover", Account: "bob", Board: "GJ", Since: "2026-06-01T12:00:00Z"}, []int64{3}},
		"no match for one":    {Filter{Event: "takeover", Account: "bob", Board: "OPS"}, []int64{}},
	} {
		if got, next := list(t, s, c.filter, ticket.Page{}); !slices.Equal(got, c.want) || next != "" {
			t.Errorf("%s: got %v, next %q, want %v", name, got, next, c.want)
		}
	}
}

func TestPagingKeepsItsPlace(t *testing.T) {
	at := func(offset int) store.SecurityEvent {
		return store.SecurityEvent{At: base.Add(time.Duration(offset) * time.Second), Event: "signin.ok", AccountName: "alice"}
	}
	other := at(1)
	other.AccountName = "bob"
	s, add := setup(t, at(2), at(1), at(1), other, at(1), at(0))
	filter := Filter{Account: "alice"}
	var got []int64
	page := ticket.Page{Limit: 2}
	for range 5 {
		ids, next := list(t, s, filter, page)
		got = append(got, ids...)
		add(at(10))
		if next == "" {
			break
		}
		page.Cursor = next
	}
	if want := []int64{1, 5, 3, 2, 6}; !slices.Equal(got, want) {
		t.Errorf("paged %v, want %v", got, want)
	}
}

func TestPageLimits(t *testing.T) {
	events := make([]store.SecurityEvent, ticket.MaxPageLimit+1)
	for i := range events {
		events[i] = store.SecurityEvent{At: base, Event: "signin.ok"}
	}
	s, _ := setup(t, events...)
	for limit, want := range map[int]int{0: ticket.DefaultPageLimit, ticket.MaxPageLimit: ticket.MaxPageLimit} {
		if ids, next := list(t, s, Filter{}, ticket.Page{Limit: limit}); len(ids) != want || next == "" {
			t.Errorf("limit %d: %d entries, next %q, want %d and a cursor", limit, len(ids), next, want)
		}
	}
}

func TestBadInput(t *testing.T) {
	s, _ := setup(t)
	encode := func(raw string) string { return base64.RawURLEncoding.EncodeToString([]byte(raw)) }
	for _, c := range []struct {
		field  string
		filter Filter
		page   ticket.Page
	}{
		{ticket.FieldLimit, Filter{}, ticket.Page{Limit: ticket.MaxPageLimit + 1}},
		{ticket.FieldLimit, Filter{}, ticket.Page{Limit: -1}},
		{ticket.FieldCursor, Filter{}, ticket.Page{Cursor: "!"}},
		{ticket.FieldCursor, Filter{}, ticket.Page{Cursor: encode("1")}},
		{ticket.FieldCursor, Filter{}, ticket.Page{Cursor: encode("1.2.3")}},
		{ticket.FieldCursor, Filter{}, ticket.Page{Cursor: encode(strings.Repeat("9", 30) + ".1")}},
		{FieldSince, Filter{Since: "yesterday"}, ticket.Page{}},
		{FieldSince, Filter{Since: "2026-06-01"}, ticket.Page{}},
	} {
		_, err := s.List(context.Background(), alice, c.filter, c.page)
		if d, _ := errs.DetailsOf(err); contract.CodeOf(err) != contract.InvalidInput || d.Field != c.field {
			t.Errorf("%+v %+v: %v, want invalid_input for %s", c.filter, c.page, err, c.field)
		}
	}
}
