package web

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
)

const statusPath = "/status"

var errStatusNotConfigured = errors.New("web: the instance status is not configured")

var healthReasons = map[string]string{
	metrics.ReasonBackupOverdue:   "The last successful backup is too old for the backup schedule.",
	metrics.ReasonWriterStuck:     "The instance has been unable to write to one of its databases for more than 5 seconds.",
	metrics.ReasonStorageFailing:  "A write failed in the last 5 minutes, because the disk is full or an I/O error occurred.",
	metrics.ReasonStoreUnreadable: "The task store cannot be read.",
}

var requestClasses = map[metrics.Class]string{
	metrics.ClassRead:        "Reading",
	metrics.ClassWrite:       "Changes",
	metrics.ClassLongPoll:    "Waiting for work",
	metrics.ClassEventStream: "Live updates",
	metrics.ClassOther:       "Unknown addresses",
}

type statusPage struct {
	Instance instance.Status
	Report   metrics.Report
}

func init() {
	register(func(s *Site, r *api.Router) {
		s.handle(r, http.MethodGet, statusPath, s.status)
	})
}

func (p statusPage) Degraded() bool { return p.Report.Status != metrics.StatusOK }

func (p statusPage) Reasons() []string {
	var out []string
	for _, reason := range p.Report.Reasons {
		if text, ok := healthReasons[reason]; ok {
			reason = text
		}
		out = append(out, reason)
	}
	return out
}

func (p statusPage) BackupAge() string { return ago(p.Report.LastBackupAge()) }

func (p statusPage) ReviewAge() string { return ago(p.Report.ReviewOldestAge()) }

func (p statusPage) ClassName(class metrics.Class) string {
	if name, ok := requestClasses[class]; ok {
		return name
	}
	return string(class)
}

func (p statusPage) AverageAnswer() string {
	answers := p.Report.ClaimNext
	if answers.Count == 0 {
		return ""
	}
	return fmt.Sprintf("%.1f ms", answers.Sum.Seconds()*1000/float64(answers.Count))
}

func (p statusPage) Within(d time.Duration) string { return d.String() }

func (s *Site) status(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	if s.deps.Metrics == nil || s.deps.Maintenance == nil {
		return errStatusNotConfigured
	}
	report, err := s.deps.Metrics.Status(r.Context(), p)
	if err != nil {
		return err
	}
	current, err := s.deps.Maintenance.Status(r.Context())
	if err != nil {
		return err
	}
	return s.render(w, r, p, "status", view{Title: "Instance status", Data: statusPage{Instance: current, Report: report}})
}
