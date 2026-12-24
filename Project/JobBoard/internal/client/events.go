package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

const (
	HeaderLastEventID = "Last-Event-ID"

	EventRefresh = "refresh"
	EventChange  = "change"

	eventSilenceLimit = 60 * time.Second
	maxEventLine      = 16 << 20
)

type BoardEvent struct {
	Name     string          `json:"-"`
	ID       string          `json:"-"`
	Seq      int64           `json:"seq"`
	At       time.Time       `json:"at"`
	Entity   string          `json:"entity"`
	EntityID int64           `json:"entity_id"`
	Change   json.RawMessage `json:"change"`
}

type EventStream struct {
	address string
	cancel  context.CancelFunc
	body    io.ReadCloser
	lines   *bufio.Scanner
}

func (c *Client) Events(ctx context.Context, board, lastEventID string) (*EventStream, error) {
	path, err := apiPath("boards", board, "events")
	if err != nil {
		return nil, err
	}
	token := c.currentToken()
	stream, err := c.openEvents(ctx, path, lastEventID, token)
	var refused *Error
	if c.renew == nil || !errors.As(err, &refused) || refused.Code != contract.AccountDisabled {
		return stream, err
	}
	replaced, renewErr := c.replaceToken(ctx, token)
	if renewErr != nil {
		return nil, renewErr
	}
	if !replaced {
		return nil, err
	}
	return c.openEvents(ctx, path, lastEventID, c.currentToken())
}

func (c *Client) openEvents(parent context.Context, path, lastEventID, token string) (*EventStream, error) {
	ctx, cancel := context.WithCancel(parent)
	req, err := c.newRequest(ctx, call{method: http.MethodGet, path: path, query: url.Values{}}, token, nil)
	if err != nil {
		cancel()
		return nil, &Error{Code: contract.InvalidInput, Message: "the request cannot be built", Err: err}
	}
	req.Header.Set("Accept", "text/event-stream")
	if lastEventID != "" {
		req.Header.Set(HeaderLastEventID, lastEventID)
	}
	silence := time.AfterFunc(c.silence, cancel)
	resp, err := c.http.Do(req)
	if err != nil {
		silence.Stop()
		cancel()
		return nil, connectionError("cannot reach the instance at "+c.address, err)
	}
	body := &watchedBody{ReadCloser: resp.Body, silence: silence, limit: c.silence}
	c.noteVersions(resp.Header)
	if resp.StatusCode != http.StatusOK {
		defer cancel()
		defer func() { _ = body.Close() }()
		raw, err := io.ReadAll(io.LimitReader(body, maxResponseBody))
		if err != nil {
			return nil, lostResponse(c.address, err).err
		}
		refused := c.judge(resp, raw, func([]byte) error { return errors.New("the answer is not an event stream") })
		return nil, refused.err
	}
	lines := bufio.NewScanner(body)
	lines.Buffer(make([]byte, 0, 64<<10), maxEventLine)
	return &EventStream{address: c.address, cancel: cancel, body: body, lines: lines}, nil
}

func (s *EventStream) Next() (BoardEvent, error) {
	var event BoardEvent
	var data []string
	for s.lines.Scan() {
		line := s.lines.Text()
		if line == "" {
			if len(data) == 0 {
				event = BoardEvent{}
				continue
			}
			if err := json.Unmarshal([]byte(strings.Join(data, "\n")), &event); err != nil {
				return BoardEvent{}, lostResponse(s.address, err).err
			}
			return event, nil
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			event.Name = value
		case "id":
			event.ID = value
		case "data":
			data = append(data, value)
		}
	}
	err := s.lines.Err()
	if err == nil {
		err = io.EOF
	}
	return BoardEvent{}, connectionError("the live updates from "+s.address+" ended", err)
}

func (s *EventStream) Close() {
	s.cancel()
	_ = s.body.Close()
}

type watchedBody struct {
	io.ReadCloser
	silence *time.Timer
	limit   time.Duration
}

func (b *watchedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 && err == nil {
		b.silence.Reset(b.limit)
	}
	return n, err
}

func (b *watchedBody) Close() error {
	b.silence.Stop()
	return b.ReadCloser.Close()
}
