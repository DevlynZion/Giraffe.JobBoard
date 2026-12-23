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
}

type Client struct {
	address string
	token   string
	source  TokenSource
	version string
	timeout time.Duration
	http    *http.Client
	sleep   func(context.Context, time.Duration) error
	jitter  func(limit time.Duration) time.Duration
	limited func(wait time.Duration)

	mu     sync.Mutex
	compat Compatibility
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
	return &Client{
		address: address,
		token:   opts.Token,
		source:  opts.TokenSource,
		version: version,
		timeout: timeout,
		http:    &http.Client{CheckRedirect: refuseRedirect},
		sleep:   sleepContext,
		jitter:  randomDuration,
		limited: opts.OnRateLimit,
		compat:  Compatibility{Client: version},
	}, nil
}

func (c *Client) Address() string {
	return c.address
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
