package client

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func createOne(c *Client, opts ...WriteOption) (Acted[Ticket], error) {
	return c.CreateTicket(context.Background(), "GJ", NewTicket{Title: "One"}, opts...)
}

func TestRetryAfterALostResponseReusesTheRequestKey(t *testing.T) {
	f := newFakeInstance(t, dropConnection, dropConnection, answer(http.StatusCreated, ticketAnswer))
	c, w := newTestClient(t, f.URL)
	got, err := createOne(c)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActedAs != "alice" || got.Data.ID != "GJ-1" || got.Data.Revision != 3 {
		t.Errorf("answer = %+v", got)
	}
	seen := f.expect(t, 3)
	key := seen[0].header.Get(HeaderIdempotencyKey)
	if key == "" {
		t.Error("the write has no request key")
	}
	for _, r := range seen {
		if r.header.Get(HeaderIdempotencyKey) != key || r.body != seen[0].body {
			t.Errorf("retry differs: key %q body %q", r.header.Get(HeaderIdempotencyKey), r.body)
		}
	}
	w.expect(t, 250*time.Millisecond, 500*time.Millisecond)
}

func TestEachWriteGetsItsOwnRequestKey(t *testing.T) {
	f := newFakeInstance(t, answer(http.StatusCreated, ticketAnswer))
	c, _ := newTestClient(t, f.URL)
	for range 2 {
		if _, err := createOne(c); err != nil {
			t.Fatal(err)
		}
	}
	seen := f.expect(t, 2)
	if seen[0].header.Get(HeaderIdempotencyKey) == seen[1].header.Get(HeaderIdempotencyKey) {
		t.Error("two writes share a request key")
	}
}

func TestOutcomeUnknownAfterRepeatedConnectionLoss(t *testing.T) {
	f := newFakeInstance(t, dropConnection)
	c, w := newTestClient(t, f.URL)
	_, err := createOne(c)
	e := asError(t, err, contract.OutcomeUnknown)
	seen := f.expect(t, 4)
	if e.RequestKey == "" || e.RequestKey != seen[0].header.Get(HeaderIdempotencyKey) {
		t.Errorf("error request key = %q, sent %q", e.RequestKey, seen[0].header.Get(HeaderIdempotencyKey))
	}
	if contract.CodeOf(err) != contract.OutcomeUnknown {
		t.Errorf("contract code = %s", contract.CodeOf(err))
	}
	w.expect(t, 250*time.Millisecond, 500*time.Millisecond, time.Second)
}

func TestAnUnknownOutcomeCanBeRetriedWithItsKey(t *testing.T) {
	f := newFakeInstance(t, dropConnection, dropConnection, dropConnection, dropConnection, answer(http.StatusCreated, ticketAnswer))
	c, _ := newTestClient(t, f.URL)
	_, err := createOne(c)
	e := asError(t, err, contract.OutcomeUnknown)
	if _, err := createOne(c, WithRequestKey(e.RequestKey)); err != nil {
		t.Fatal(err)
	}
	if got := f.expect(t, 5)[4].header.Get(HeaderIdempotencyKey); got != e.RequestKey {
		t.Errorf("key = %q, want %q", got, e.RequestKey)
	}
}

func TestInvalidRequestKeyIsNotSent(t *testing.T) {
	f := newFakeInstance(t, answer(http.StatusCreated, ticketAnswer))
	c, _ := newTestClient(t, f.URL)
	for _, key := range []string{"", "has space", "line\nbreak", strings.Repeat("k", 129)} {
		_, err := createOne(c, WithRequestKey(key))
		wantCode(t, err, contract.InvalidInput)
	}
	f.expect(t, 0)
}

func TestUnusableAnswersToAWriteLeaveTheOutcomeUnknown(t *testing.T) {
	for name, step := range map[string]http.HandlerFunc{
		"success that is not JSON":  answer(http.StatusOK, "<html>"),
		"success without data":      answer(http.StatusOK, `{"ok":true}`),
		"truncated success":         answer(http.StatusCreated, ticketAnswer, "Content-Length", "5000"),
		"gateway error page":        answer(http.StatusBadGateway, "bad gateway"),
		"request timeout page":      answer(http.StatusRequestTimeout, "timeout"),
		"error envelope saying ok":  answer(http.StatusInternalServerError, `{"error":{"code":"ok"}}`),
		"empty internal error page": answer(http.StatusInternalServerError, ""),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeInstance(t, step)
			c, _ := newTestClient(t, f.URL)
			_, err := createOne(c)
			wantCode(t, err, contract.OutcomeUnknown)
			f.expect(t, 4)
		})
	}
}

func TestRefusalAfterALostResponse(t *testing.T) {
	for code, want := range map[contract.Code]contract.Code{
		contract.Maintenance:         contract.OutcomeUnknown,
		contract.IdentityNotResolved: contract.OutcomeUnknown,
		contract.RateLimited:         contract.OutcomeUnknown,
		contract.Internal:            contract.OutcomeUnknown,
		"code_from_the_future":       contract.OutcomeUnknown,
		contract.AlreadyClaimed:      contract.AlreadyClaimed,
		contract.Conflict:            contract.Conflict,
	} {
		t.Run(string(code), func(t *testing.T) {
			f := newFakeInstance(t, dropConnection, refuse(code))
			c, _ := newTestClient(t, f.URL)
			_, err := createOne(c)
			wantCode(t, err, want)
		})
	}
}

func unusedAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := "http://" + l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

func TestAWriteThatNeverConnectsIsAConnectionError(t *testing.T) {
	c, w := newTestClient(t, unusedAddress(t))
	_, err := createOne(c)
	wantCode(t, err, contract.ConnectionError)
	w.expect(t, 250*time.Millisecond, 500*time.Millisecond, time.Second)
}

func TestReadsAreNotRetriedAfterAConnectionError(t *testing.T) {
	f := newFakeInstance(t, dropConnection)
	c, w := newTestClient(t, f.URL)
	_, err := c.Ticket(context.Background(), "GJ-1")
	wantCode(t, err, contract.ConnectionError)
	f.expect(t, 1)
	w.expect(t)
}

func TestAnotherServerOrRedirectIsAConnectionErrorAndGetsNoToken(t *testing.T) {
	target := newFakeInstance(t, answer(http.StatusOK, ticketAnswer))
	for name, step := range map[string]http.HandlerFunc{
		"redirect":  answer(http.StatusTemporaryRedirect, "", "Location", target.URL),
		"not found": answer(http.StatusNotFound, "404 page not found"),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeInstance(t, step)
			c, _ := newTestClient(t, f.URL)
			_, err := createOne(c)
			wantCode(t, err, contract.ConnectionError)
			f.expect(t, 1)
		})
	}
	target.expect(t, 0)
}

func TestRateLimitWaitsRetryAfterPlusJitter(t *testing.T) {
	f := newFakeInstance(t,
		refuse(contract.RateLimited, "Retry-After", "2"),
		answer(http.StatusTooManyRequests, `{"error":{"code":"rate_limited","message":"slow down","details":{"retry_after_ms":40}}}`),
		refuse(contract.RateLimited),
		answer(http.StatusCreated, ticketAnswer))
	c, w := newTestClient(t, f.URL)
	var limit time.Duration
	c.jitter = func(d time.Duration) time.Duration {
		limit = d
		return 7 * time.Millisecond
	}
	if _, err := createOne(c); err != nil {
		t.Fatal(err)
	}
	if limit != 500*time.Millisecond {
		t.Errorf("jitter limit = %v", limit)
	}
	w.expect(t, 2007*time.Millisecond, 47*time.Millisecond, 1007*time.Millisecond)
	seen := f.expect(t, 4)
	if seen[0].header.Get(HeaderIdempotencyKey) != seen[3].header.Get(HeaderIdempotencyKey) {
		t.Error("the rate-limit retry changed the request key")
	}
}

func TestRateLimitGivesUpAfterThreeRetries(t *testing.T) {
	f := newFakeInstance(t, refuse(contract.RateLimited, "Retry-After", "1"))
	c, _ := newTestClient(t, f.URL)
	_, err := createOne(c)
	wantCode(t, err, contract.RateLimited)
	f.expect(t, 4)
	_, err = c.Ticket(context.Background(), "GJ-1")
	wantCode(t, err, contract.RateLimited)
	f.expect(t, 8)
}

func TestRandomDurationStaysWithinItsLimit(t *testing.T) {
	for range 200 {
		if d := randomDuration(3); d < 0 || d > 3 {
			t.Fatalf("randomDuration(3) = %d", d)
		}
	}
}

func TestSleepContextStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepContext(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v", err)
	}
	if err := sleepContext(context.Background(), time.Microsecond); err != nil {
		t.Errorf("error = %v", err)
	}
}

func TestCancellingASentWriteLeavesTheOutcomeUnknown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := newFakeInstance(t, func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	})
	c, _ := newTestClient(t, f.URL)
	_, err := c.CreateTicket(ctx, "GJ", NewTicket{Title: "One"})
	wantCode(t, err, contract.OutcomeUnknown)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v does not wrap the cancellation", err)
	}
	f.expect(t, 1)
}

func TestCancellingARateLimitWaitReportsTheRefusal(t *testing.T) {
	f := newFakeInstance(t, refuse(contract.RateLimited))
	c, _ := newTestClient(t, f.URL)
	c.sleep = func(context.Context, time.Duration) error { return context.Canceled }
	_, err := createOne(c)
	wantCode(t, err, contract.RateLimited)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v does not wrap the cancellation", err)
	}
}

func TestASilentInstanceTimesOut(t *testing.T) {
	f := newFakeInstance(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	c, _ := newTestClient(t, f.URL)
	c.timeout = 50 * time.Millisecond
	_, err := createOne(c)
	wantCode(t, err, contract.OutcomeUnknown)
	f.expect(t, 4)
}

func TestErrorsDecodeIntoContractCodes(t *testing.T) {
	for _, entry := range contract.Table() {
		if entry.Code == contract.OK || entry.Source != contract.SourceServer || entry.Code == contract.RateLimited {
			continue
		}
		t.Run(string(entry.Code), func(t *testing.T) {
			f := newFakeInstance(t, refuse(entry.Code))
			c, _ := newTestClient(t, f.URL)
			_, err := createOne(c)
			wantCode(t, err, entry.Code)
			if contract.CodeOf(err).ExitCode() != entry.ExitCode {
				t.Errorf("exit code = %d, want %d", contract.CodeOf(err).ExitCode(), entry.ExitCode)
			}
			f.expect(t, 1)
		})
	}
}

func TestErrorDetailsAreDecoded(t *testing.T) {
	f := newFakeInstance(t, answer(http.StatusConflict, `{"error":{"code":"already_claimed","message":"already claimed: held by bob","details":{"holder":"bob","since":"2026-12-23T10:00:00Z","blockers":[4]}}}`))
	c, _ := newTestClient(t, f.URL)
	_, err := createOne(c)
	e := asError(t, err, contract.AlreadyClaimed)
	if e.Details.Holder != "bob" || !e.Details.Since.Equal(time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)) || len(e.Details.Blockers) != 1 {
		t.Errorf("details = %+v", e.Details)
	}
	if e.Error() != "already claimed: held by bob" {
		t.Errorf("message = %q", e.Error())
	}
}

func TestUnreadableDetailsKeepTheCode(t *testing.T) {
	f := newFakeInstance(t, answer(http.StatusConflict, `{"error":{"code":"blocked","details":{"blockers":["new shape"]}}}`))
	c, _ := newTestClient(t, f.URL)
	_, err := createOne(c)
	wantCode(t, err, contract.Blocked)
}

func TestHeadersOfAWrite(t *testing.T) {
	f := newFakeInstance(t, answer(http.StatusCreated, ticketAnswer))
	c, _ := newTestClient(t, f.URL)
	if _, err := createOne(c); err != nil {
		t.Fatal(err)
	}
	h := f.expect(t, 1)[0].header
	for name, want := range map[string]string{
		HeaderAuthorization: "Bearer jbt_test",
		HeaderTokenSource:   "store",
		HeaderClientVersion: "1.2.3",
		"Content-Type":      "application/json",
	} {
		if h.Get(name) != want {
			t.Errorf("%s = %q, want %q", name, h.Get(name), want)
		}
	}
}

func TestNewRefusesBadOptions(t *testing.T) {
	for name, opts := range map[string]Options{
		"address":         {Address: "localhost:7744"},
		"token":           {Address: "http://localhost", Token: "a\nb", TokenSource: TokenFromEnv},
		"no token source": {Address: "http://localhost", Token: "jbt_x"},
		"token source":    {Address: "http://localhost", Token: "jbt_x", TokenSource: "guess"},
		"version":         {Address: "http://localhost", Version: "1\r\n2"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := New(opts)
			wantCode(t, err, contract.InvalidInput)
			if opts.Token != "" && strings.Contains(err.Error(), opts.Token) {
				t.Error("the error shows the token")
			}
		})
	}
}

func TestRetryAfterIsBounded(t *testing.T) {
	for _, tc := range []struct {
		header string
		ms     int64
		want   time.Duration
	}{
		{"0", 0, 0},
		{"900", 0, 15 * time.Minute},
		{"901", 0, 15 * time.Minute},
		{"9223372036854775807", 0, 15 * time.Minute},
		{"-1", 0, time.Second},
		{"", 1 << 62, 15 * time.Minute},
		{"", 40, 40 * time.Millisecond},
	} {
		h := http.Header{}
		h.Set("Retry-After", tc.header)
		if got := retryAfter(h, Details{RetryAfterMS: tc.ms}); got != tc.want {
			t.Errorf("retryAfter(%q, %d ms) = %v, want %v", tc.header, tc.ms, got, tc.want)
		}
	}
}

func TestTheCallerHearsOfARateLimitWait(t *testing.T) {
	f := newFakeInstance(t, refuse(contract.RateLimited, "Retry-After", "2"), answer(http.StatusCreated, ticketAnswer))
	var heard []time.Duration
	c, err := New(Options{Address: f.URL, OnRateLimit: func(wait time.Duration) { heard = append(heard, wait) }})
	if err != nil {
		t.Fatal(err)
	}
	w := &waits{}
	c.sleep = w.sleep
	if _, err := createOne(c); err != nil {
		t.Fatal(err)
	}
	if len(heard) != 1 || heard[0] < 2*time.Second || heard[0] > 2500*time.Millisecond {
		t.Errorf("heard %v", heard)
	}
	w.expect(t, heard...)
}
