package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/securitylog"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	securityLogPath = "/security-log"

	secondsTime    = "2006-01-02 15:04:05 UTC"
	inputTime      = "2006-01-02T15:04:05"
	inputTimeShort = "2006-01-02T15:04"
)

var errSecurityLogNotConfigured = errors.New("web: the security log service is not configured")

type securityLogPage struct {
	Filter  securitylog.Filter
	Cursor  string
	Rows    []securityRow
	Next    string
	Problem string
}

type securityRow struct {
	store.SecurityEvent
}

func init() {
	register(func(s *Site, r *api.Router) {
		s.handle(r, http.MethodGet, securityLogPath, s.securityLog)
	})
}

func (e securityRow) When() string { return e.At.UTC().Format(secondsTime) }

func (e securityRow) Via() string {
	if name, ok := interfaceNames[e.Interface]; ok {
		return name
	}
	return e.Interface
}

func (e securityRow) DetailText() string { return string(e.Details) }

func (p securityLogPage) Active() bool { return len(p.query("")) > 0 }

func (p securityLogPage) ClearURL() string { return securityLogPath }

func (p securityLogPage) NewestURL() string { return withQuery(securityLogPath, p.query("")) }

func (p securityLogPage) OlderURL() string { return withQuery(securityLogPath, p.query(p.Next)) }

func (p securityLogPage) SinceInput() string {
	at, err := time.Parse(time.RFC3339Nano, sinceTime(p.Filter.Since))
	if err != nil {
		return ""
	}
	return at.UTC().Format(inputTime)
}

func (p securityLogPage) query(cursor string) url.Values {
	query := url.Values{}
	for field, value := range map[string]string{
		securitylog.FieldEvent:   p.Filter.Event,
		securitylog.FieldAccount: p.Filter.Account,
		securitylog.FieldBoard:   p.Filter.Board,
		securitylog.FieldSince:   p.Filter.Since,
		ticket.FieldCursor:       cursor,
	} {
		if value != "" {
			query.Set(field, value)
		}
	}
	return query
}

func sinceTime(raw string) string {
	for _, layout := range []string{inputTime, inputTimeShort} {
		if at, err := time.Parse(layout, raw); err == nil {
			return at.Format(time.RFC3339Nano)
		}
	}
	return raw
}

func (s *Site) securityLog(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	if s.deps.SecurityLog == nil {
		return errSecurityLogNotConfigured
	}
	query := r.URL.Query()
	get := func(field string) string { return strings.TrimSpace(query.Get(field)) }
	page := securityLogPage{
		Filter: securitylog.Filter{
			Event:   get(securitylog.FieldEvent),
			Account: get(securitylog.FieldAccount),
			Board:   get(securitylog.FieldBoard),
			Since:   get(securitylog.FieldSince),
		},
		Cursor: get(ticket.FieldCursor),
	}
	filter := page.Filter
	filter.Since = sinceTime(filter.Since)
	found, err := s.deps.SecurityLog.List(r.Context(), p, filter, ticket.Page{Cursor: page.Cursor})
	problem, isProblem := filterProblem(err)
	if err != nil && !isProblem {
		return err
	}
	page.Problem, page.Next = problem, found.NextCursor
	for _, e := range found.Entries {
		page.Rows = append(page.Rows, securityRow{SecurityEvent: e})
	}
	return s.render(w, r, p, "security_log", view{Title: "Security log", Data: page})
}
