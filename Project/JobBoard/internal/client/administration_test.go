package client

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func TestAdministrationRequests(t *testing.T) {
	const item = `{"data":{"id":7},"acted_as":"alice"}`
	ctx := context.Background()
	confirmed := WithStepUp("S1")
	expiry := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, answer, method, target, body string
		stepUp                             bool
		call                               func(*Client) error
	}{
		{"accounts", `{"data":[{"id":7}]}`, "GET", "/api/v1/accounts", "", false, func(c *Client) error {
			got, err := c.Accounts(ctx, false, PageOptions{})
			if len(got.Items) != 1 || got.Items[0].ID != 7 || got.NextCursor != "" {
				t.Errorf("accounts = %+v", got)
			}
			return err
		}},
		{"accounts with disabled ones", `{"data":[]}`, "GET", "/api/v1/accounts?include_disabled=true", "", false, func(c *Client) error {
			_, err := c.Accounts(ctx, true, PageOptions{})
			return err
		}},
		{"a page of accounts", `{"data":[{"id":7}],"next_cursor":"n"}`, "GET", "/api/v1/accounts?cursor=c&limit=5", "", false, func(c *Client) error {
			got, err := c.Accounts(ctx, false, PageOptions{Limit: 5, Cursor: "c"})
			if len(got.Items) != 1 || got.NextCursor != "n" {
				t.Errorf("page = %+v", got)
			}
			return err
		}},
		{"boards", `{"data":[{"key":"GJ"}]}`, "GET", "/api/v1/boards", "", false, func(c *Client) error {
			got, err := c.Boards(ctx, false)
			if len(got) != 1 || got[0].Key != "GJ" {
				t.Errorf("boards = %+v", got)
			}
			return err
		}},
		{"archived boards", `{"data":[]}`, "GET", "/api/v1/boards?archived=true", "", false, func(c *Client) error {
			_, err := c.Boards(ctx, true)
			return err
		}},
		{"disable", item, "POST", "/api/v1/accounts/claude@x/disable", `{"reason":"gone"}`, true, func(c *Client) error {
			_, err := c.DisableAccount(ctx, "claude@x", "gone", confirmed)
			return err
		}},
		{"enable", item, "POST", "/api/v1/accounts/bob/enable", "", true, func(c *Client) error {
			_, err := c.EnableAccount(ctx, "bob", confirmed)
			return err
		}},
		{"preview the clean-up", `{"data":{"accounts":[{"id":7}],"reason":"r","more":true}}`, "GET", "/api/v1/accounts/cleanup-preview", "", false, func(c *Client) error {
			got, err := c.PreviewCleanUp(ctx)
			if len(got.Accounts) != 1 || !got.More {
				t.Errorf("preview = %+v", got)
			}
			return err
		}},
		{"clean up", `{"data":{"disabled":[{"id":7,"name":"x"}],"skipped":[8],"reason":"r"},"acted_as":"alice"}`, "POST", "/api/v1/accounts/cleanup", `{"account_ids":[7,8]}`, true, func(c *Client) error {
			got, err := c.CleanUpAccounts(ctx, []int64{7, 8}, confirmed)
			if len(got.Data.Disabled) != 1 || len(got.Data.Skipped) != 1 {
				t.Errorf("cleaned = %+v", got)
			}
			return err
		}},
		{"invite", `{"data":{"id":7,"code":"c","join_url":"u"},"acted_as":"alice"}`, "POST", "/api/v1/invitations", `{"suggested_name":"bob"}`, true, func(c *Client) error {
			got, err := c.Invite(ctx, "bob", confirmed)
			if got.Data.ID != 7 || got.Data.Code != "c" || got.Data.JoinURL != "u" {
				t.Errorf("invited = %+v", got)
			}
			return err
		}},
		{"create an enrollment credential", `{"data":{"id":7,"credential":"jbe_x"},"acted_as":"alice"}`, "POST", "/api/v1/boards/GJ/enrollment-credentials", `{"lifetime_seconds":60,"max_uses":2}`, true, func(c *Client) error {
			got, err := c.CreateEnrollmentCredential(ctx, "GJ", EnrollmentLimits{LifetimeSeconds: 60, MaxUses: 2}, confirmed)
			if got.Data.ID != 7 || got.Data.Credential != "jbe_x" {
				t.Errorf("created = %+v", got)
			}
			return err
		}},
		{"enrollment credentials", `{"data":[]}`, "GET", "/api/v1/boards/GJ/enrollment-credentials", "", false, func(c *Client) error {
			_, err := c.EnrollmentCredentials(ctx, "GJ")
			return err
		}},
		{"revoke an enrollment credential", item, "DELETE", "/api/v1/boards/GJ/enrollment-credentials/7", "", true, func(c *Client) error {
			_, err := c.RevokeEnrollmentCredential(ctx, "GJ", 7, confirmed)
			return err
		}},
		{"tokens", `{"data":[]}`, "GET", "/api/v1/tokens", "", false, func(c *Client) error {
			_, err := c.Tokens(ctx)
			return err
		}},
		{"tokens of another account", `{"data":[{"id":7,"hint":"ab12"}]}`, "GET", "/api/v1/accounts/bob/tokens", "", true, func(c *Client) error {
			got, err := c.TokensOf(ctx, "bob", confirmed)
			if len(got) != 1 || got[0].Hint != "ab12" {
				t.Errorf("tokens = %+v", got)
			}
			return err
		}},
		{"create a token", `{"data":{"id":7,"token":"jbt_x"},"acted_as":"alice"}`, "POST", "/api/v1/tokens", `{"label":"ci","expires_at":"2027-01-01T00:00:00Z"}`, true, func(c *Client) error {
			got, err := c.CreateToken(ctx, "ci", expiry, confirmed)
			if got.Data.ID != 7 || got.Data.Token != "jbt_x" {
				t.Errorf("created = %+v", got)
			}
			return err
		}},
		{"create a token without an expiry", item, "POST", "/api/v1/tokens", `{"label":"ci"}`, false, func(c *Client) error {
			_, err := c.CreateToken(ctx, "ci", time.Time{})
			return err
		}},
		{"revoke a token of another account", item, "DELETE", "/api/v1/accounts/bob/tokens/7", "", true, func(c *Client) error {
			_, err := c.RevokeTokenOf(ctx, "bob", 7, confirmed)
			return err
		}},
		{"grant triage", item, "PUT", "/api/v1/boards/GJ/members/claude@x/triage", "", true, func(c *Client) error {
			_, err := c.GrantTriage(ctx, "GJ", "claude@x", confirmed)
			return err
		}},
		{"revoke triage", item, "DELETE", "/api/v1/boards/GJ/members/claude@x/triage", "", true, func(c *Client) error {
			_, err := c.RevokeTriage(ctx, "GJ", "claude@x", confirmed)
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
			if sent := got.header.Get(HeaderStepUp); (sent == "S1") != tc.stepUp || sent != "" && !tc.stepUp {
				t.Errorf("step-up sent = %q", sent)
			}
		})
	}
}

func TestStepUpRefusalNamesTheConfirmation(t *testing.T) {
	f := newFakeInstance(t, answer(http.StatusForbidden, `{"error":{"code":"step_up_required","message":"confirm","details":{"step_up_id":"S1","url":"http://localhost/step-up/S1"}}}`))
	c, _ := newTestClient(t, f.URL)
	_, err := c.EnableAccount(context.Background(), "bob")
	if e := asError(t, err, contract.StepUpRequired); e.Details.StepUpID != "S1" || e.Details.URL != "http://localhost/step-up/S1" {
		t.Errorf("details = %+v", e.Details)
	}
}

func TestStepUpOutlivesTheDefaultTimeout(t *testing.T) {
	f := newFakeInstance(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		answer(http.StatusOK, `{"data":{"id":"S1","status":"approved"}}`)(w, r)
	})
	c, _ := newTestClient(t, f.URL)
	c.timeout = 100 * time.Millisecond
	got, err := c.StepUp(context.Background(), "S1")
	if err != nil || got.Status != StepUpApproved {
		t.Fatalf("step-up = %+v, %v", got, err)
	}
	if seen := f.expect(t, 1)[0]; seen.target != "/api/v1/step-ups/S1" {
		t.Errorf("target = %q", seen.target)
	}
}

func TestAdministrationConstantsMatchTheInstance(t *testing.T) {
	for got, want := range map[string]string{
		HeaderStepUp:    stepup.Header,
		StepUpPending:   string(stepup.StatusPending),
		StepUpApproved:  string(stepup.StatusApproved),
		StepUpRejected:  string(stepup.StatusRejected),
		StepUpUsed:      string(stepup.StatusUsed),
		StepUpExpired:   string(stepup.StatusExpired),
		AccountDisabled: string(store.AccountDisabled),
	} {
		if got != want {
			t.Errorf("client uses %q, the instance %q", got, want)
		}
	}
	if stepUpWait < stepup.MaxWait {
		t.Errorf("the client waits %s, the instance up to %s", stepUpWait, stepup.MaxWait)
	}
}
