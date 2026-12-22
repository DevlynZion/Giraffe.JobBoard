package securitylog

import (
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	FieldEvent   = "event"
	FieldAccount = "account"
	FieldBoard   = "board"
	FieldSince   = "since"
)

var (
	errPageCursor = errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldCursor, Reason: "is not a cursor returned by this list"})
	errSince      = errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldSince, Reason: "must be an RFC 3339 time, such as 2027-01-31T00:00:00Z"})
)

type Filter struct {
	Event   string
	Account string
	Board   string
	Since   string
}

type Page struct {
	Entries    []store.SecurityEvent
	NextCursor string
}

type Service struct {
	store *store.Store
}

func New(st *store.Store) *Service {
	return &Service{store: st}
}

func (s *Service) List(ctx context.Context, p auth.Principal, filter Filter, page ticket.Page) (Page, error) {
	if err := authz.Can(ctx, p, authz.ViewSecurityLog, authz.Target{}); err != nil {
		return Page{}, err
	}
	limit, err := page.RowLimit()
	if err != nil {
		return Page{}, err
	}
	before, err := keyBefore(page.Cursor)
	if err != nil {
		return Page{}, err
	}
	since, err := parseSince(filter.Since)
	if err != nil {
		return Page{}, err
	}
	var out Page
	err = s.store.SecurityRead(ctx, func(sec *store.Security) error {
		var err error
		out.Entries, err = sec.EventPage(ctx, store.SecurityEventQuery{
			Event:       strings.TrimSpace(filter.Event),
			AccountName: strings.TrimSpace(filter.Account),
			BoardKey:    strings.ToUpper(strings.TrimSpace(filter.Board)),
			Since:       since,
			Before:      before,
			MaxRows:     limit + 1,
		})
		return err
	})
	if err != nil {
		return Page{}, err
	}
	if len(out.Entries) > limit {
		out.Entries = out.Entries[:limit]
		last := out.Entries[limit-1]
		out.NextCursor = cursor(store.SecurityEventKey{At: last.At.UnixMilli(), ID: last.ID})
	}
	return out, nil
}

func parseSince(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return math.MinInt64, nil
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return 0, errSince
	}
	return at.UnixMilli(), nil
}

func cursor(k store.SecurityEventKey) string {
	return base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, "%d.%d", k.At, k.ID))
}

func keyBefore(raw string) (store.SecurityEventKey, error) {
	if raw == "" {
		return store.SecurityEventKey{At: math.MaxInt64, ID: math.MaxInt64}, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return store.SecurityEventKey{}, errPageCursor
	}
	var k store.SecurityEventKey
	if _, err := fmt.Sscanf(string(decoded), "%d.%d", &k.At, &k.ID); err != nil || cursor(k) != raw {
		return store.SecurityEventKey{}, errPageCursor
	}
	return k, nil
}
