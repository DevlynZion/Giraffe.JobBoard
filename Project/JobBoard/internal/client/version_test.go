package client

import (
	"context"
	"net/http"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func TestBelowTheMinimumWritesAreRefusedAndReadsAreNot(t *testing.T) {
	f := newFakeInstance(t, answer(http.StatusOK, ticketAnswer, HeaderMinClientVersion, "2.0.0", HeaderRecommendedClientVersion, "2.1.0"))
	c, _ := newTestClient(t, f.URL)
	ctx := context.Background()
	if _, err := c.Ticket(ctx, "GJ-1"); err != nil {
		t.Fatal(err)
	}
	_, err := createOne(c)
	e := asError(t, err, contract.ClientTooOld)
	if e.Details.Reason != "upgrade the client to 2.0.0 or later" {
		t.Errorf("reason = %q", e.Details.Reason)
	}
	f.expect(t, 1)
	if _, err := c.Ticket(ctx, "GJ-1"); err != nil {
		t.Errorf("read: %v", err)
	}
	f.expect(t, 2)
	if c.Compatibility().Notice() == "" {
		t.Error("no notice below the minimum")
	}
}

func TestServerRefusalOfAnOldClientIsLearned(t *testing.T) {
	f := newFakeInstance(t, refuse(contract.ClientTooOld, HeaderMinClientVersion, "2.0.0"))
	c, _ := newTestClient(t, f.URL)
	for range 2 {
		_, err := createOne(c)
		wantCode(t, err, contract.ClientTooOld)
	}
	f.expect(t, 1)
}

func TestBelowTheRecommendedVersionGivesANotice(t *testing.T) {
	f := newFakeInstance(t, answer(http.StatusCreated, ticketAnswer, HeaderMinClientVersion, "1.0.0", HeaderRecommendedClientVersion, "1.3.0"))
	c, _ := newTestClient(t, f.URL)
	if got := c.Compatibility().Notice(); got != "" {
		t.Errorf("notice before any answer = %q", got)
	}
	for range 2 {
		if _, err := createOne(c); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := c.Compatibility().Notice(), "jobboard 1.2.3 is older than this instance recommends; upgrade to 1.3.0 or later"; got != want {
		t.Errorf("notice = %q, want %q", got, want)
	}
}

func TestUnreadableVersionHeadersAreIgnored(t *testing.T) {
	f := newFakeInstance(t,
		answer(http.StatusOK, ticketAnswer, HeaderMinClientVersion, "1.0.0"),
		answer(http.StatusOK, ticketAnswer, HeaderMinClientVersion, "9 (ask your admin)"))
	c, _ := newTestClient(t, f.URL)
	for range 2 {
		if _, err := c.Ticket(context.Background(), "GJ-1"); err != nil {
			t.Fatal(err)
		}
	}
	if got := c.Compatibility().Minimum; got != "1.0.0" {
		t.Errorf("minimum = %q", got)
	}
}

func TestOlder(t *testing.T) {
	for _, tc := range []struct {
		client, wanted string
		want           bool
	}{
		{"1.2.3", "1.2.3", false},
		{"1.2.3", "1.2.4", true},
		{"1.10.0", "1.9.0", false},
		{"v1.2", "1.2.1", true},
		{"1.2.3-rc1", "1.2.3", false},
		{"2.0.0", "1.9.9", false},
		{"dev", "1.0.0", false},
		{"", "1.0.0", false},
		{"1.0.0", "", false},
		{"1.0.0.0", "2.0.0", false},
		{"1.-1", "2.0.0", false},
	} {
		if got := Older(tc.client, tc.wanted); got != tc.want {
			t.Errorf("Older(%q, %q) = %v", tc.client, tc.wanted, got)
		}
	}
}
