package web

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

type pullBadge struct {
	Name   string
	URL    string
	Status string
	Synced time.Time
}

func pullBadges(pulls []ticket.PullRequestStatus) []pullBadge {
	var out []pullBadge
	for _, p := range pulls {
		if p.SyncedAt.IsZero() {
			continue
		}
		out = append(out, pullBadge{
			Name:   fmt.Sprintf("PR #%d", p.Number),
			URL:    fmt.Sprintf("https://github.com/%s/%s/pull/%d", url.PathEscape(p.Owner), url.PathEscape(p.Repo), p.Number),
			Status: pullStatus(p),
			Synced: p.SyncedAt,
		})
	}
	return out
}

func pullStatus(p ticket.PullRequestStatus) string {
	state := p.State
	if p.Draft && state == "open" {
		state = "draft"
	}
	parts := []string{state}
	if p.Checks != "" && p.Checks != "none" {
		parts = append(parts, "checks "+p.Checks)
	}
	if p.ReviewDecision != "" {
		parts = append(parts, strings.ToLower(strings.ReplaceAll(p.ReviewDecision, "_", " ")))
	}
	return strings.Join(parts, ", ")
}

func priorityName(p ticket.Priority) string {
	name := string(p)
	return strings.ToUpper(name[:min(1, len(name))]) + name[min(1, len(name)):]
}
