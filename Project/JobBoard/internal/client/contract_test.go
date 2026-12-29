package client

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func realInstance(t *testing.T) *httptest.Server {
	t.Helper()
	h, err := api.NewHandler(api.NewLogger(io.Discard, false), api.Deps{})
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func TestConstantsMatchTheInstance(t *testing.T) {
	for got, want := range map[string]string{
		HeaderAuthorization:            api.HeaderAuthorization,
		HeaderTokenSource:              api.HeaderTokenSource,
		HeaderClientVersion:            api.HeaderClientVersion,
		HeaderMinClientVersion:         api.HeaderMinClientVersion,
		HeaderRecommendedClientVersion: api.HeaderRecommendedClientVersion,
		HeaderIdempotencyKey:           api.HeaderIdempotencyKey,
		HeaderStepUp:                   api.HeaderStepUp,
		apiPrefix:                      api.APIPrefix,
		string(TokenFromEnv):           string(token.SourceEnv),
		string(TokenFromStore):         string(token.SourceStore),
		string(TokenFromFlag):          string(token.SourceFlag),
	} {
		if got != want {
			t.Errorf("client uses %q, the instance %q", got, want)
		}
	}
	if maxRequestKeyLength != api.MaxIdempotencyKeyLength {
		t.Errorf("request key length = %d, the instance allows %d", maxRequestKeyLength, api.MaxIdempotencyKeyLength)
	}
}

func TestAgainstTheRealHandler(t *testing.T) {
	c, _ := newTestClient(t, realInstance(t).URL)
	if _, err := c.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := c.Compatibility(); got.Minimum != api.MinClientVersion || got.Recommended != api.RecommendedClientVersion {
		t.Errorf("compatibility = %+v", got)
	}
	_, err := createOne(c)
	wantCode(t, err, contract.IdentityNotResolved)
}

func TestTypesMatchThePublishedSchemas(t *testing.T) {
	resp, err := http.Get(realInstance(t).URL + "/api/v1/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]any `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]any{
		"Ticket":           Ticket{},
		"TicketHold":       TicketHold{},
		"RelatedTicket":    RelatedTicket{},
		"CatalogueEntry":   CatalogueEntry{},
		"ClaimedTicket":    ClaimedTicket{},
		"ListedTicket":     ListedTicket{},
		"EpicSummary":      EpicSummary{},
		"EpicProgress":     EpicProgress{},
		"EpicMergeTicket":  EpicMergeTicket{},
		"TicketPerson":     Person{},
		"ActivityEntry":    ActivityEntry{},
		"Comment":          Comment{},
		"Link":             Link{},
		"Subtask":          Subtask{},
		"Identity":         Identity{},
		"AgentSession":     AgentSession{},
		"Heartbeat":        Heartbeat{},
		"InstanceIdentity": InstanceIdentity{},

		"Account":               Account{},
		"AccountCleanup":        CleanUp{},
		"AccountCleanupPreview": CleanUpPreview{},
		"Invitation":            Invitation{},
		"EnrollmentCredential":  EnrollmentCredential{},
		"APIToken":              APIToken{},
		"TriageMember":          TriageMember{},
		"Setting":               Setting{},
		"AIDetectSigns":         DetectSigns{},
		"AIProduct":             AIProduct{},
		"AIModel":               AIModel{},
		"Board":                 Board{},
		"ClearoutPreview":       ClearoutPreview{},
		"Clearout":              Clearout{},
		"Redaction":             Redaction{},
		"PullRequestSync":       PullRequestSync{},
		"PullRequestWait":       PullRequestWait{},
		"SyncedPullRequest":     SyncedPullRequest{},
		"IssueImport":           IssueImport{},
		"SecurityLogEntry":      SecurityLogEntry{},
	} {
		want := slices.Sorted(maps.Keys(doc.Components.Schemas[name].Properties))
		if len(want) == 0 {
			t.Errorf("the API publishes no schema %s", name)
			continue
		}
		var got []string
		for i := range reflect.TypeOf(v).NumField() {
			tag, _, _ := strings.Cut(reflect.TypeOf(v).Field(i).Tag.Get("json"), ",")
			got = append(got, tag)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s fields:\n client %v\n schema %v", name, got, want)
		}
	}
}

func TestVersionGateMatchesTheInstance(t *testing.T) {
	address := realInstance(t).URL
	for _, version := range []string{"0.0.9", "v0.0.9", "0.0.9-rc1", "0", "0.1", "0.1.0", "0.1.0-rc1", "0.0.10", "1.0.0", "0.0.9.1", "0.-1", "dev", "+1", ".", "0.0.x"} {
		req, err := http.NewRequest(http.MethodPost, address+"/api/v1/cli-signins", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(HeaderIdempotencyKey, "k")
		req.Header.Set(HeaderClientVersion, version)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		refused := resp.StatusCode == contract.ClientTooOld.HTTPStatus()
		if got := Older(version, api.MinClientVersion); got != refused {
			t.Errorf("version %q: client says too old = %v, the instance %v", version, got, refused)
		}
	}
}
