package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
)

var errStepUpsNotConfigured = errors.New("web: step-up confirmation is not configured")

func init() {
	register(func(s *Site, r *api.Router) {
		s.handle(r, http.MethodGet, stepup.WebPath+"{id}", s.stepUp)
	})
}

type stepUpPage struct {
	ID           string
	Status       stepup.Status
	Action       string
	Description  string
	Params       string
	FromTerminal bool
	Requested    string
	SecondsLeft  int64
	TimeLeft     string
}

func (s *Site) stepUp(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	if s.deps.StepUps == nil {
		return errStepUpsNotConfigured
	}
	request, err := s.deps.StepUps.Get(r.Context(), p.AccountID, r.PathValue("id"))
	if err != nil {
		return err
	}
	params, err := readableJSON(request.Params)
	if err != nil {
		return err
	}
	left := secondsUntil(request.ExpiresAt, time.Now())
	return s.render(w, r, p, "stepup", view{Title: "Confirm an action", Data: stepUpPage{
		ID:           request.ID,
		Status:       request.Status,
		Action:       request.Action,
		Description:  sanitize.Terminal(request.Description),
		Params:       params,
		FromTerminal: request.ViaToken,
		Requested:    pageTimeOf(request.CreatedAt),
		SecondsLeft:  left,
		TimeLeft:     fmt.Sprintf("%d min %d s", left/60, left%60),
	}})
}

func secondsUntil(at, now time.Time) int64 {
	return int64((max(at.Sub(now), 0) + time.Second - 1) / time.Second)
}

func readableJSON(raw json.RawMessage) (string, error) {
	var indented bytes.Buffer
	if err := json.Indent(&indented, raw, "", "  "); err != nil {
		return "", fmt.Errorf("web: step-up parameters: %w", err)
	}
	var out strings.Builder
	for _, r := range indented.String() {
		if r == '\n' || unicode.IsPrint(r) {
			out.WriteRune(r)
			continue
		}
		for _, unit := range utf16.Encode([]rune{r}) {
			fmt.Fprintf(&out, "\\u%04x", unit)
		}
	}
	return out.String(), nil
}
