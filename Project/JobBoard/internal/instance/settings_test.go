package instance

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
)

func TestRunServesSettingsAndCatalogueAdministration(t *testing.T) {
	deps := captureDeps(t)
	r := startRun(t, Config{DataDir: filepath.Join(t.TempDir(), "inst"), Port: portPtr(0)})
	token := issueTestToken(t, <-deps)
	for i, c := range []struct{ method, path, payload string }{
		{http.MethodPut, "/settings/backup_keep", `{"value":3}`},
		{http.MethodPost, "/catalogue/products/claude/retire", ``},
		{http.MethodPost, "/backups", ``},
	} {
		req, err := http.NewRequest(c.method, fmt.Sprintf("http://127.0.0.1:%d%s%s", r.running.Port, api.APIPrefix, c.path), strings.NewReader(c.payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(api.HeaderAuthorization, "Bearer "+token)
		req.Header.Set(api.HeaderTokenSource, "store")
		req.Header.Set(api.HeaderIdempotencyKey, fmt.Sprintf("key-%d", i))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		err = json.NewDecoder(resp.Body).Decode(&body)
		_ = resp.Body.Close()
		if err != nil || body.Error.Code != "step_up_required" {
			t.Errorf("%s %s = %d %q (%v), want step_up_required", c.method, c.path, resp.StatusCode, body.Error.Code, err)
		}
	}
}
