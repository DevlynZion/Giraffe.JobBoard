package web

import (
	"context"
	"errors"
	"net/url"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
)

var errEventsNotConfigured = errors.New("web: live updates are not configured")

type live struct {
	Stream string
	Seq    int64
}

func (s *Site) liveBoard(ctx context.Context, p auth.Principal, boardKey string, sel events.Selector) (*live, error) {
	if s.deps.Events == nil {
		return nil, errEventsNotConfigured
	}
	stream, err := s.deps.Events.Open(ctx, p.AccountID, boardKey, sel)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	resume, err := s.deps.Events.Resume(ctx, stream, "")
	if err != nil {
		return nil, err
	}
	target := api.APIPrefix + "/boards/" + url.PathEscape(boardKey) + "/events"
	query := url.Values{}
	if sel.Ticket != "" {
		query.Set("ticket", sel.Ticket)
	}
	if sel.Epic != "" {
		query.Set("epic", sel.Epic)
	}
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	return &live{Stream: target, Seq: resume.Head}, nil
}
