package client

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

const (
	HeaderAuthorization            = "Authorization"
	HeaderTokenSource              = "Jobboard-Token-Source"
	HeaderClientVersion            = "Jobboard-Client-Version"
	HeaderMinClientVersion         = "Jobboard-Min-Client-Version"
	HeaderRecommendedClientVersion = "Jobboard-Recommended-Client-Version"
	HeaderIdempotencyKey           = "Idempotency-Key"
	HeaderStepUp                   = "Jobboard-Step-Up"
)

const (
	DefaultTimeout = 30 * time.Second

	maxLostRetries      = 3
	maxRateLimitRetries = 3
	backoffBase         = 250 * time.Millisecond
	maxRateLimitJitter  = 500 * time.Millisecond
	defaultRetryAfter   = time.Second
	maxRetryAfter       = 15 * time.Minute
	maxResponseBody     = 32 << 20
)

type TokenSource string

const (
	TokenFromEnv   TokenSource = "env"
	TokenFromStore TokenSource = "store"
	TokenFromFlag  TokenSource = "flag"
)

type Options struct {
	Address     string
	Token       string
	TokenSource TokenSource
	Version     string
	Timeout     time.Duration
	OnRateLimit func(wait time.Duration)
	RenewToken  func(ctx context.Context) (string, error)

	SingleAttempt  bool
	KeepConnection bool
}

type Client struct {
	address string
	source  TokenSource
	version string
	timeout time.Duration
	silence time.Duration
	http    *http.Client
	sleep   func(context.Context, time.Duration) error
	jitter  func(limit time.Duration) time.Duration
	limited func(wait time.Duration)
	renew   func(context.Context) (string, error)
	once    bool

	renewing sync.Mutex
	mu       sync.Mutex
	token    string
	compat   Compatibility
}

func New(opts Options) (*Client, error) {
	address, err := NormalizeAddress(opts.Address)
	if err != nil {
		return nil, err
	}
	if !printableASCII(opts.Token) {
		return nil, invalid("token", "must be printable ASCII without spaces")
	}
	if opts.Token != "" {
		switch opts.TokenSource {
		case TokenFromEnv, TokenFromStore, TokenFromFlag:
		default:
			return nil, invalid("token source", "must be env, store or flag")
		}
	}
	version := strings.TrimSpace(opts.Version)
	if !printableASCII(version) {
		return nil, invalid("version", "must be printable ASCII without spaces")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	httpClient := &http.Client{CheckRedirect: refuseRedirect}
	if opts.KeepConnection {
		httpClient.Transport = keptConnection()
	}
	return &Client{
		address: address,
		token:   opts.Token,
		source:  opts.TokenSource,
		version: version,
		timeout: timeout,
		silence: eventSilenceLimit,
		http:    httpClient,
		sleep:   sleepContext,
		jitter:  randomDuration,
		limited: opts.OnRateLimit,
		renew:   opts.RenewToken,
		once:    opts.SingleAttempt,
		compat:  Compatibility{Client: version},
	}, nil
}

func (c *Client) Address() string {
	return c.address
}

func (c *Client) currentToken() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token
}

func (c *Client) replaceToken(ctx context.Context, refused string) (bool, error) {
	c.renewing.Lock()
	defer c.renewing.Unlock()
	if c.currentToken() != refused {
		return true, nil
	}
	token, err := c.renew(ctx)
	if err != nil || token == "" {
		return false, err
	}
	if !printableASCII(token) {
		return false, invalid("token", "must be printable ASCII without spaces")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = token
	return true, nil
}

func keptConnection() *http.Transport {
	return &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        1,
		TLSHandshakeTimeout: 10 * time.Second,
	}
}

func refuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func randomDuration(limit time.Duration) time.Duration {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(limit)+1))
	if err != nil {
		return limit
	}
	return time.Duration(n.Int64())
}

func NewRequestKey() string {
	return rand.Text()
}

func printableASCII(s string) bool {
	for _, b := range []byte(s) {
		if b < 0x21 || b > 0x7e {
			return false
		}
	}
	return true
}

func invalid(field, reason string) *Error {
	return &Error{
		Code:    contract.InvalidInput,
		Message: fmt.Sprintf("invalid input: field %s; %s", field, reason),
		Details: Details{Field: field, Reason: reason},
	}
}

func interrupted(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, context.Canceled)
}
