package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	DefaultBaseURL = "https://api.github.com"

	callTimeout = 30 * time.Second
	tokenMargin = 5 * time.Minute
	maxBody     = 16 << 20
	apiVersion  = "2022-11-28"
	accept      = "application/vnd.github+json"
	userAgent   = "jobboard"
)

type Client struct {
	Budget  *Budget
	BaseURL string
	HTTP    *http.Client
	Logger  *slog.Logger

	source Source
	now    func() time.Time

	turn       chan struct{}
	credential Credential
	token      string
	expiresAt  time.Time
}

type Reply struct {
	ETag        string
	NotModified bool
}

type answer struct {
	status int
	header http.Header
	body   []byte
}

func New(st *store.Store, values *settings.Service, source Source) *Client {
	return &Client{
		Budget:  newBudget(st, values),
		BaseURL: DefaultBaseURL,
		HTTP:    &http.Client{Timeout: callTimeout},
		Logger:  slog.New(slog.DiscardHandler),
		source:  source,
		now:     time.Now,
		turn:    make(chan struct{}, 1),
	}
}

func (c *Client) Get(ctx context.Context, path, etag string, out any) (Reply, error) {
	got, err := c.call(ctx, http.MethodGet, path, etag, nil)
	if err != nil {
		return Reply{}, err
	}
	reply := Reply{ETag: got.header.Get("ETag")}
	if got.status == http.StatusNotModified {
		reply.NotModified = true
		if reply.ETag == "" {
			reply.ETag = etag
		}
		return reply, nil
	}
	if out == nil {
		return reply, nil
	}
	if err := json.Unmarshal(got.body, out); err != nil {
		return Reply{}, fmt.Errorf("%w to GET %s: %w", ErrBadAnswer, path, err)
	}
	return reply, nil
}

func (c *Client) GraphQL(ctx context.Context, query string, variables map[string]any, out any) error {
	body, err := json.Marshal(struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables,omitempty"`
	}{query, variables})
	if err != nil {
		return fmt.Errorf("github: encode the GraphQL query: %w", err)
	}
	got, err := c.call(ctx, http.MethodPost, "/graphql", "", body)
	if err != nil {
		return err
	}
	var result struct {
		Data   json.RawMessage `json:"data"`
		Errors GraphQLErrors   `json:"errors"`
	}
	if err := json.Unmarshal(got.body, &result); err != nil {
		return fmt.Errorf("%w to a GraphQL query: %w", ErrBadAnswer, err)
	}
	if result.Errors.rateLimited() {
		return c.limited(ctx, limitFrom(got.header, c.now()))
	}
	if out != nil && len(result.Data) > 0 {
		if err := json.Unmarshal(result.Data, out); err != nil {
			return fmt.Errorf("%w to a GraphQL query: %w", ErrBadAnswer, err)
		}
	}
	if len(result.Errors) > 0 {
		return result.Errors
	}
	return nil
}

func (c *Client) call(ctx context.Context, method, path, etag string, body []byte) (answer, error) {
	if !strings.HasPrefix(path, "/") {
		return answer{}, fmt.Errorf("github: the path %q must start with a slash", path)
	}
	if err := c.Budget.checkRetry(ctx); err != nil {
		return answer{}, err
	}
	token, err := c.installationToken(ctx)
	if err != nil {
		return answer{}, err
	}
	got, err := c.send(ctx, method, path, token, etag, body)
	if err != nil {
		return answer{}, err
	}
	if err := c.Budget.record(context.WithoutCancel(ctx), got.header); err != nil {
		c.Logger.Warn("could not record the GitHub budget", "error", err)
	}
	if got.status == http.StatusUnauthorized {
		c.dropToken(token)
	}
	return got, c.check(ctx, got)
}

func (c *Client) check(ctx context.Context, got answer) error {
	if got.status/100 == 2 || got.status == http.StatusNotModified {
		return nil
	}
	var problem struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(got.body, &problem)
	if limit := statusLimit(got.status, got.header, problem.Message, c.now()); limit != nil {
		return c.limited(ctx, limit)
	}
	return &StatusError{Status: got.status, Message: problem.Message}
}

func (c *Client) limited(ctx context.Context, limit *RateLimitError) error {
	if limit.Secondary {
		if err := c.Budget.recordRetry(context.WithoutCancel(ctx), limit.RetryAt); err != nil {
			c.Logger.Warn("could not record the GitHub retry time", "error", err)
		}
	}
	c.Logger.Warn("GitHub rate limit reached", "retry_at", limit.RetryAt, "secondary", limit.Secondary)
	return limit
}

func (c *Client) installationToken(ctx context.Context) (string, error) {
	select {
	case c.turn <- struct{}{}:
	case <-ctx.Done():
		return "", fmt.Errorf("github: wait for an installation token: %w", ctx.Err())
	}
	defer func() { <-c.turn }()
	credential, err := c.source()
	if err != nil {
		return "", err
	}
	if credential.key == nil {
		return "", ErrNotConfigured
	}
	if !credential.equal(c.credential) {
		c.credential, c.token = credential, ""
		c.Budget.forget()
	}
	if c.token != "" && c.now().Before(c.expiresAt.Add(-tokenMargin)) {
		return c.token, nil
	}
	c.token = ""
	jwt, err := credential.jwt(c.now())
	if err != nil {
		return "", err
	}
	got, err := c.send(ctx, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", credential.InstallationID), jwt, "", nil)
	if err != nil {
		return "", err
	}
	if err := c.check(ctx, got); err != nil {
		var refused *StatusError
		if errors.As(err, &refused) && refused.Status/100 == 4 {
			return "", fmt.Errorf("%w: %w", ErrAppRefused, err)
		}
		return "", fmt.Errorf("github: get an installation token: %w", err)
	}
	var minted struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(got.body, &minted); err != nil || minted.Token == "" {
		return "", fmt.Errorf("%w: get an installation token: the answer has no usable token", ErrBadAnswer)
	}
	c.token, c.expiresAt = minted.Token, minted.ExpiresAt
	return c.token, nil
}

func (c *Client) dropToken(token string) {
	c.turn <- struct{}{}
	defer func() { <-c.turn }()
	if c.token == token {
		c.token = ""
	}
}

func (c *Client) send(ctx context.Context, method, path, bearer, etag string, body []byte) (got answer, err error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.BaseURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return answer{}, fmt.Errorf("github: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return answer{}, fmt.Errorf("github: %w", err)
	}
	defer func() { err = errors.Join(err, resp.Body.Close()) }()
	read, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return answer{}, fmt.Errorf("%w to %s %s: %w", ErrBadAnswer, method, path, err)
	}
	if len(read) > maxBody {
		return answer{}, fmt.Errorf("%w to %s %s: it is larger than %d bytes", ErrBadAnswer, method, path, maxBody)
	}
	return answer{status: resp.StatusCode, header: resp.Header, body: read}, nil
}
