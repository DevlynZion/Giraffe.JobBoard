package contract

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite Document/Contract.md from the table")

const docPath = "../../../../Document/Contract.md"

func TestRequiredCodesArePresent(t *testing.T) {
	required := []Code{
		OK, NotFound, AlreadyClaimed, Blocked, Conflict, NoWork, NotEnrolled, IdentityNotResolved,
		RateLimited, ConnectionError, OutcomeUnknown, Forbidden, InvalidInput, TooLarge, PossibleSecret,
		TakenOver, Stale, AtRisk, AccountDisabled, StepUpRequired, Maintenance, ClientTooOld,
		SchemaTooNew, ReviewNotEnabled, ClaimLimit, Internal, SetupProblem,
		GitHubUnavailable,
	}
	for _, c := range required {
		if _, ok := Lookup(c); !ok {
			t.Errorf("code %q missing from the table", c)
		}
	}
}

func TestCodesAndExitCodesAreUnique(t *testing.T) {
	codes := map[Code]bool{}
	exits := map[int]Code{}
	for _, e := range Table() {
		if codes[e.Code] {
			t.Errorf("code %q appears twice", e.Code)
		}
		codes[e.Code] = true
		if other, dup := exits[e.ExitCode]; dup {
			t.Errorf("exit code %d used by %q and %q", e.ExitCode, other, e.Code)
		}
		exits[e.ExitCode] = e.Code
	}
}

func TestExitCodesFollowTheRules(t *testing.T) {
	for _, e := range Table() {
		switch {
		case e.Code == OK:
			if e.ExitCode != 0 {
				t.Errorf("ok exit code = %d, want 0", e.ExitCode)
			}
		case e.ExitCode < 2 || e.ExitCode > 125:
			t.Errorf("%q exit code = %d, want 2..125", e.Code, e.ExitCode)
		}
	}
}

func TestHTTPStatusesAreValid(t *testing.T) {
	for _, e := range Table() {
		if http.StatusText(e.HTTPStatus) == "" {
			t.Errorf("%q has unknown HTTP status %d", e.Code, e.HTTPStatus)
		}
		if e.Code == OK {
			if e.HTTPStatus < 200 || e.HTTPStatus > 299 {
				t.Errorf("ok HTTP status = %d, want 2xx", e.HTTPStatus)
			}
			continue
		}
		if e.HTTPStatus < 400 || e.HTTPStatus > 599 {
			t.Errorf("%q HTTP status = %d, want 4xx or 5xx", e.Code, e.HTTPStatus)
		}
	}
}

func TestEntriesAreComplete(t *testing.T) {
	for _, e := range Table() {
		if e.Description == "" {
			t.Errorf("%q has no description", e.Code)
		}
		if e.Source != SourceServer && e.Source != SourceClient {
			t.Errorf("%q has unknown source %q", e.Code, e.Source)
		}
		if strings.ContainsAny(string(e.Code)+e.Description, "|\n") {
			t.Errorf("%q contains a character that breaks the Markdown table", e.Code)
		}
	}
}

func TestTableReturnsACopy(t *testing.T) {
	got := Table()
	got[0].ExitCode = 99
	if e, _ := Lookup(OK); e.ExitCode != 0 {
		t.Fatalf("changing Table() result changed the contract")
	}
}

type codedErr struct{ code Code }

func (e codedErr) Error() string      { return string(e.code) }
func (e codedErr) ContractCode() Code { return e.code }

func TestCodeOf(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want Code
	}{
		{"nil is ok", nil, OK},
		{"coded error", codedErr{Blocked}, Blocked},
		{"wrapped coded error", fmt.Errorf("claim 7: %w", codedErr{AlreadyClaimed}), AlreadyClaimed},
		{"joined coded error", errors.Join(errors.New("first"), codedErr{NoWork}), NoWork},
		{"unknown error", errors.New("boom"), Internal},
		{"code missing from the table", codedErr{Code("made_up")}, Internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CodeOf(tt.err); got != tt.want {
				t.Errorf("CodeOf = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCodeStatusAndExitCode(t *testing.T) {
	if got := AlreadyClaimed.HTTPStatus(); got != http.StatusConflict {
		t.Errorf("already_claimed HTTP status = %d", got)
	}
	if got := AlreadyClaimed.ExitCode(); got != 3 {
		t.Errorf("already_claimed exit code = %d", got)
	}
	unknown := Code("made_up")
	if got := unknown.HTTPStatus(); got != http.StatusInternalServerError {
		t.Errorf("unknown HTTP status = %d, want 500", got)
	}
	if got := unknown.ExitCode(); got != ExitUnexpected {
		t.Errorf("unknown exit code = %d, want %d", got, ExitUnexpected)
	}
}

func TestContractDocInSync(t *testing.T) {
	want := Markdown()
	if *update {
		if err := os.WriteFile(docPath, []byte(want), 0o600); err != nil {
			t.Fatalf("write %s: %v", docPath, err)
		}
		return
	}
	raw, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("read %s: %v", docPath, err)
	}
	got := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if got != want {
		t.Fatalf("Document/Contract.md is out of date: run `go test ./internal/contract -update` from Project/JobBoard")
	}
}
