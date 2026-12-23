package client

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/clisignin"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func TestSignInRequests(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, answer, method, target, body string
		public                             bool
		call                               func(*Client) error
	}{
		{"instance", `{"data":{"instance_uid":"u1","name":"Home"}}`, "GET", "/api/v1/instance", "", true, func(c *Client) error {
			got, err := c.InstanceIdentity(ctx)
			if got != (InstanceIdentity{UID: "u1", Name: "Home"}) {
				t.Errorf("instance = %+v", got)
			}
			return err
		}},
		{"start", `{"data":{"public_id":"p1","user_code":"BCDF-GHJK","poll_secret":"s","approve_url":"http://localhost:1/cli-signin/p1","expires_in":600}}`,
			"POST", "/api/v1/cli-signins", `{"client_label":"laptop"}`, true, func(c *Client) error {
				got, err := c.StartSignIn(ctx, "laptop")
				if got != (CLISignIn{PublicID: "p1", UserCode: "BCDF-GHJK", PollSecret: "s", ApproveURL: "http://localhost:1/cli-signin/p1", ExpiresIn: 600}) {
					t.Errorf("sign-in = %+v", got)
				}
				return err
			}},
		{"collect", `{"data":{"status":"collected","token":"jbt_1","account":"alice"},"acted_as":"alice"}`,
			"POST", "/api/v1/cli-signins/p1/collect", `{"poll_secret":"s"}`, true, func(c *Client) error {
				got, err := c.CollectSignIn(ctx, CLISignIn{PublicID: "p1", PollSecret: "s"})
				if got != (CollectedSignIn{Status: SignInCollected, Token: "jbt_1", Account: "alice"}) {
					t.Errorf("collected = %+v", got)
				}
				return err
			}},
		{"revoke", `{"data":{"id":4},"acted_as":"alice"}`, "DELETE", "/api/v1/tokens/4", "", false, func(c *Client) error {
			got, err := c.RevokeToken(ctx, 4)
			if got.Data.ID != 4 || got.ActedAs != "alice" {
				t.Errorf("revoked = %+v", got)
			}
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeInstance(t, answer(http.StatusOK, tc.answer))
			c, _ := newTestClient(t, f.URL)
			if err := tc.call(c); err != nil {
				t.Fatal(err)
			}
			got := f.expect(t, 1)[0]
			if got.method != tc.method || got.target != tc.target || got.body != tc.body {
				t.Errorf("request = %s %s %s\nwant %s %s %s", got.method, got.target, got.body, tc.method, tc.target, tc.body)
			}
			if sent := got.header.Get(HeaderAuthorization) != ""; sent == tc.public {
				t.Errorf("token sent = %v", sent)
			}
		})
	}
}

func TestInstanceIdentityNeedsIDAndName(t *testing.T) {
	for _, data := range []string{`{}`, `{"name":"Home"}`, `{"instance_uid":"u1"}`} {
		c, _ := newTestClient(t, newFakeInstance(t, answer(http.StatusOK, `{"data":`+data+`}`)).URL)
		_, err := c.InstanceIdentity(context.Background())
		wantCode(t, err, contract.ConnectionError)
	}
}

func TestCollectOutlivesTheDefaultTimeoutWhileWaiting(t *testing.T) {
	f := newFakeInstance(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		answer(http.StatusOK, `{"data":{"status":"pending"}}`)(w, r)
	})
	c, _ := newTestClient(t, f.URL)
	c.timeout = 100 * time.Millisecond
	if got, err := c.CollectSignIn(context.Background(), CLISignIn{PublicID: "p1", PollSecret: "s"}); err != nil || got.Status != SignInPending {
		t.Fatalf("collected = %+v, %v", got, err)
	}
	f.expect(t, 1)
}

func TestCollectErrorsHoldNoSecret(t *testing.T) {
	c, _ := newTestClient(t, newFakeInstance(t, dropConnection).URL)
	_, err := c.CollectSignIn(context.Background(), CLISignIn{PublicID: "p1", PollSecret: "hush"})
	wantCode(t, err, contract.OutcomeUnknown)
	if strings.Contains(err.Error(), "hush") {
		t.Errorf("the error shows the poll secret: %v", err)
	}
}

func TestSignInConstantsMatchTheInstance(t *testing.T) {
	for got, want := range map[string]clisignin.Status{
		SignInPending:   clisignin.StatusPending,
		SignInRejected:  clisignin.StatusRejected,
		SignInExpired:   clisignin.StatusExpired,
		SignInCollected: clisignin.StatusCollected,
	} {
		if got != string(want) {
			t.Errorf("client uses %q, the instance %q", got, want)
		}
	}
	if collectWait != clisignin.MaxWait || collectWait >= api.LongPollWriteTimeout {
		t.Errorf("collect waits %s, the instance %s", collectWait, clisignin.MaxWait)
	}
}
