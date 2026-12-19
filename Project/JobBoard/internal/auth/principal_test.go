package auth

import (
	"context"
	"testing"
	"time"
)

func TestPrincipalRoundTrip(t *testing.T) {
	if _, ok := PrincipalFrom(context.Background()); ok {
		t.Fatal("an empty context has a principal")
	}
	p := Principal{AccountID: 7, Kind: KindAgent, Name: "claude@wt", TokenID: 3, Scope: ScopeFull}
	got, ok := PrincipalFrom(WithPrincipal(context.Background(), p))
	if !ok || got != p {
		t.Fatalf("PrincipalFrom = %+v, %v", got, ok)
	}
	if _, ok := PrincipalFrom(WithPrincipal(context.Background(), Principal{})); ok {
		t.Fatal("a principal without an account counts as resolved")
	}
}

func TestCanAdminister(t *testing.T) {
	cases := []struct {
		p    Principal
		want bool
	}{
		{Principal{Kind: KindHuman, Scope: ScopeFull}, true},
		{Principal{Kind: KindHuman, Scope: ScopeNoAdmin}, false},
		{Principal{Kind: KindHuman}, false},
		{Principal{Kind: KindAgent, Scope: ScopeFull}, false},
	}
	for _, c := range cases {
		if got := c.p.CanAdminister(); got != c.want {
			t.Errorf("%+v.CanAdminister() = %v, want %v", c.p, got, c.want)
		}
	}
}

func TestFailureCounterPerSource(t *testing.T) {
	c := NewFailureCounter()
	at := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	c.RecordFailure("127.0.0.1", at)
	c.RecordFailure("127.0.0.1", at.Add(time.Second))
	c.RecordFailure("::1", at)
	if got := c.Failures("127.0.0.1"); got.Count != 2 || !got.Last.Equal(at.Add(time.Second)) {
		t.Fatalf("127.0.0.1 = %+v", got)
	}
	if got := c.Failures("::1"); got.Count != 1 {
		t.Fatalf("::1 = %+v", got)
	}
	if got := c.Failures("10.0.0.1"); got.Count != 0 {
		t.Fatalf("unseen source = %+v", got)
	}
	c.Reset("127.0.0.1")
	if got := c.Failures("127.0.0.1"); got.Count != 0 {
		t.Fatalf("after reset = %+v", got)
	}
}
