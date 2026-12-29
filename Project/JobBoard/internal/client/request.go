package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

const (
	apiPrefix           = "/api/v1"
	maxRequestKeyLength = 128
)

type Acted[T any] struct {
	Data    T      `json:"data"`
	ActedAs string `json:"acted_as"`
}

type Page[T any] struct {
	Items      []T    `json:"data"`
	NextCursor string `json:"next_cursor,omitempty"`
}

type PageOptions struct {
	Limit  int
	Cursor string
}

func (p PageOptions) addTo(query url.Values) {
	if p.Limit != 0 {
		query.Set("limit", strconv.Itoa(p.Limit))
	}
	setQuery(query, "cursor", p.Cursor)
}

func setQuery(query url.Values, name, value string) {
	if value != "" {
		query.Set(name, value)
	}
}

type WriteOption func(*call)

func WithRequestKey(key string) WriteOption {
	return func(c *call) {
		c.key = key
	}
}

type call struct {
	method  string
	path    string
	query   url.Values
	body    any
	key     string
	timeout time.Duration
	stepUp  string
	public  bool
	inert   bool
}

type bodyPerAttempt func() any

func changesNothing(c *call) {
	c.inert = true
}

func (c call) isWrite() bool {
	return c.method != http.MethodGet
}

func apiPath(segments ...string) (string, error) {
	var b strings.Builder
	b.WriteString(apiPrefix)
	for _, s := range segments {
		if s == "" || s == "." || s == ".." {
			return "", invalid("id", fmt.Sprintf("%q cannot name a board, ticket or other object", s))
		}
		b.WriteString("/" + url.PathEscape(s))
	}
	return b.String(), nil
}

func get[T any](ctx context.Context, c *Client, query url.Values, segments ...string) (T, error) {
	var out struct {
		Data T `json:"data"`
	}
	err := c.read(ctx, query, &out, segments...)
	return out.Data, err
}

func getPage[T any](ctx context.Context, c *Client, query url.Values, segments ...string) (Page[T], error) {
	var out Page[T]
	err := c.read(ctx, query, &out, segments...)
	return out, err
}

func (c *Client) read(ctx context.Context, query url.Values, out any, segments ...string) error {
	path, err := apiPath(segments...)
	if err != nil {
		return err
	}
	return c.do(ctx, call{method: http.MethodGet, path: path, query: query}, envelopeInto(out))
}

func write[T any](ctx context.Context, c *Client, method string, body any, timeout time.Duration, opts []WriteOption, segments ...string) (Acted[T], error) {
	path, err := apiPath(segments...)
	if err != nil {
		return Acted[T]{}, err
	}
	req := call{method: method, path: path, body: body, key: NewRequestKey(), timeout: timeout}
	for _, opt := range opts {
		opt(&req)
	}
	if req.key == "" || len(req.key) > maxRequestKeyLength || !printableASCII(req.key) {
		return Acted[T]{}, invalid(HeaderIdempotencyKey, "the request key must be 1 to 128 printable ASCII characters without spaces")
	}
	var out Acted[T]
	if err := c.do(ctx, req, envelopeInto(&out)); err != nil {
		return Acted[T]{}, err
	}
	return out, nil
}

func envelopeInto(out any) func([]byte) error {
	return func(raw []byte) error {
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return err
		}
		if envelope.Data == nil {
			return errors.New("the response has no data")
		}
		return json.Unmarshal(raw, out)
	}
}

type outcome struct {
	err        *Error
	lost       bool
	mayBeDone  bool
	retryAfter time.Duration
}

func (c *Client) do(ctx context.Context, req call, decode func([]byte) error) error {
	if req.isWrite() {
		if err := c.checkWritable(); err != nil {
			return err
		}
	}
	mayBeDone, renewed := false, false
	lostRetries, limitRetries := 0, 0
	for {
		body, err := encodeBody(req.body)
		if err != nil {
			return &Error{Code: contract.InvalidInput, Message: "the request cannot be encoded", Err: err}
		}
		token := c.currentToken()
		got := c.attempt(ctx, req, token, body, decode)
		if got.err == nil {
			return nil
		}
		mayBeDone = mayBeDone || got.mayBeDone
		var wait time.Duration
		switch {
		case interrupted(ctx, got.err):
			return settle(req, got.err, mayBeDone)
		case got.err.Code == contract.AccountDisabled && c.renew != nil && !req.public && !renewed && !mayBeDone:
			renewed = true
			replaced, err := c.replaceToken(ctx, token)
			if err != nil {
				return renewalFailed(req, err)
			}
			if !replaced {
				return settle(req, got.err, mayBeDone)
			}
			continue
		case got.err.Code == contract.RateLimited && !c.once && limitRetries < maxRateLimitRetries:
			limitRetries++
			wait = got.retryAfter + c.jitter(maxRateLimitJitter)
			if c.limited != nil {
				c.limited(wait)
			}
		case req.isWrite() && got.lost && !c.once && lostRetries < maxLostRetries:
			wait = backoffBase << lostRetries
			lostRetries++
		default:
			return settle(req, got.err, mayBeDone)
		}
		if err := c.sleep(ctx, wait); err != nil {
			stopped := *got.err
			stopped.Err = errors.Join(got.err.Err, err)
			return settle(req, &stopped, mayBeDone)
		}
	}
}

func encodeBody(body any) ([]byte, error) {
	if perAttempt, ok := body.(bodyPerAttempt); ok {
		body = perAttempt()
	}
	if body == nil {
		return nil, nil
	}
	return json.Marshal(body)
}

func renewalFailed(req call, err error) error {
	if !req.isWrite() {
		return err
	}
	failed := Error{Code: contract.Unexpected, Message: "the token of the disabled account cannot be replaced", Err: err}
	if known, ok := err.(*Error); ok {
		failed = *known
	}
	failed.RequestKey = req.key
	return &failed
}

func settle(req call, err *Error, mayBeDone bool) error {
	if !req.isWrite() || req.inert {
		return err
	}
	if mayBeDone && leavesOutcomeOpen(err.Code) {
		return outcomeUnknown(req.key, err)
	}
	err.RequestKey, err.AnswerLost = req.key, mayBeDone
	return err
}

func (c *Client) attempt(ctx context.Context, req call, token string, body []byte, decode func([]byte) error) outcome {
	timeout := req.timeout
	if timeout <= 0 {
		timeout = c.timeout
	}
	attemptCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var connected atomic.Bool
	attemptCtx = httptrace.WithClientTrace(attemptCtx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	httpReq, err := c.newRequest(attemptCtx, req, token, body)
	if err != nil {
		return outcome{err: &Error{Code: contract.InvalidInput, Message: "the request cannot be built", Err: err}}
	}
	resp, err := c.http.Do(httpReq)
	if err != nil {
		if connected.Load() {
			return lostResponse(c.address, err)
		}
		return outcome{err: connectionError("cannot reach the instance at "+c.address, err), lost: true}
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody+1))
	if err != nil {
		return lostResponse(c.address, err)
	}
	if len(raw) > maxResponseBody {
		return lostResponse(c.address, fmt.Errorf("the response is larger than %d bytes", maxResponseBody))
	}
	c.noteVersions(resp.Header)
	return c.judge(resp, raw, decode)
}

func (c *Client) newRequest(ctx context.Context, req call, token string, body []byte) (*http.Request, error) {
	target := c.address + req.path
	if len(req.query) > 0 {
		target += "?" + req.query.Encode()
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, req.method, target, reader)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")
	if body != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if c.version != "" {
		httpReq.Header.Set(HeaderClientVersion, c.version)
	}
	if token != "" && !req.public {
		httpReq.Header.Set(HeaderAuthorization, "Bearer "+token)
		httpReq.Header.Set(HeaderTokenSource, string(c.source))
	}
	if req.isWrite() {
		httpReq.Header.Set(HeaderIdempotencyKey, req.key)
	}
	if req.stepUp != "" {
		httpReq.Header.Set(HeaderStepUp, req.stepUp)
	}
	return httpReq, nil
}

func (c *Client) judge(resp *http.Response, raw []byte, decode func([]byte) error) outcome {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err := decode(raw); err != nil {
			return lostResponse(c.address, fmt.Errorf("the answer (HTTP %d) is not a JobBoard response: %w", resp.StatusCode, err))
		}
		return outcome{}
	}
	if apiErr, ok := decodeError(raw); ok {
		apiErr.Status = resp.StatusCode
		return outcome{err: apiErr, retryAfter: retryAfter(resp.Header, apiErr.Details)}
	}
	unexpected := fmt.Errorf("the answer (HTTP %d) is not a JobBoard response", resp.StatusCode)
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout {
		return lostResponse(c.address, unexpected)
	}
	stranger := connectionError("no JobBoard instance answers at "+c.address, unexpected)
	stranger.Status = resp.StatusCode
	return outcome{err: stranger}
}

func lostResponse(address string, err error) outcome {
	return outcome{err: connectionError("no usable response from the instance at "+address, err), lost: true, mayBeDone: true}
}

func decodeError(raw []byte) (*Error, bool) {
	var envelope struct {
		Error struct {
			Code    contract.Code   `json:"code"`
			Message string          `json:"message"`
			Details json.RawMessage `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, false
	}
	e := envelope.Error
	if e.Code == "" || e.Code == contract.OK {
		return nil, false
	}
	if e.Message == "" {
		e.Message = string(e.Code)
	}
	var details Details
	_ = json.Unmarshal(e.Details, &details)
	return &Error{Code: e.Code, Message: e.Message, Details: details}, true
}

func retryAfter(h http.Header, d Details) time.Duration {
	if seconds, err := strconv.ParseInt(strings.TrimSpace(h.Get("Retry-After")), 10, 64); err == nil && seconds >= 0 {
		return boundedWait(seconds, time.Second)
	}
	if d.RetryAfterMS > 0 {
		return boundedWait(d.RetryAfterMS, time.Millisecond)
	}
	return defaultRetryAfter
}

func boundedWait(count int64, unit time.Duration) time.Duration {
	return time.Duration(min(count, int64(maxRetryAfter/unit))) * unit
}
