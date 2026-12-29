package output

import (
	"fmt"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func (p *Printer) PullRequestSync(got client.PullRequestSync) error {
	if got.PullRequests == nil {
		got.PullRequests = []client.SyncedPullRequest{}
	}
	text := line(got.Ticket+": "+syncOutcome(got.Outcome)) + "\n" + pullRequestsText(got.PullRequests)
	if !got.NextSyncAt.IsZero() {
		text += "GitHub can be asked again at " + stamp(got.NextSyncAt) + "\n"
	}
	return p.result(text, got)
}

func syncOutcome(outcome string) string {
	switch outcome {
	case client.SyncFetched:
		return "status fetched from GitHub now"
	case client.SyncCached:
		return "last known status; GitHub was not asked now"
	case client.SyncPaused:
		return "last known status; GitHub was not asked, because the instance's GitHub budget is below its reserve"
	case client.SyncFailed:
		return "the sync FAILED, so this is only the last known status"
	}
	return outcome
}

func (p *Printer) PullRequestWait(got client.PullRequestWait) error {
	if got.PullRequests == nil {
		got.PullRequests = []client.SyncedPullRequest{}
	}
	outcome := "no change yet"
	if got.Changed {
		outcome = "changed"
	}
	return p.result(line(got.Ticket+": "+outcome)+"\n"+pullRequestsText(got.PullRequests)+
		line("For the next wait: --since "+got.Since)+"\n", got)
}

func pullRequestsText(pulls []client.SyncedPullRequest) string {
	text := listText(list[client.SyncedPullRequest]{Items: pulls}, "pull request", func(pull client.SyncedPullRequest) []string {
		return []string{pullRequestName(pull), pullRequestStatus(pull), pullRequestAge(pull), pullRequestBranches(pull)}
	})
	for _, pull := range pulls {
		if pull.LastError == "" {
			continue
		}
		failed := pullRequestName(pull) + ": the last sync failed: " + pull.LastError
		if !pull.RetryAfterAt.IsZero() {
			failed += "; GitHub accepts the next call at " + stamp(pull.RetryAfterAt)
		}
		text += line(failed) + "\n"
	}
	return text
}

func pullRequestName(pull client.SyncedPullRequest) string {
	return fmt.Sprintf("%s/%s#%d", pull.Owner, pull.Repo, pull.Number)
}

func pullRequestStatus(pull client.SyncedPullRequest) string {
	if pull.State == "" {
		return "status unknown"
	}
	status := []string{pull.State}
	if pull.Draft {
		status = append(status, "draft")
	}
	if pull.Checks != "" {
		status = append(status, "checks "+pull.Checks)
	}
	if pull.ReviewDecision != "" {
		status = append(status, "review "+pull.ReviewDecision)
	}
	return strings.Join(status, ", ")
}

func pullRequestAge(pull client.SyncedPullRequest) string {
	age := "never synchronised"
	if pull.SyncedAt != nil {
		age = "as of " + stamp(*pull.SyncedAt)
		if pull.AgeSeconds != nil {
			age += " (" + Span(time.Duration(*pull.AgeSeconds)*time.Second) + " ago)"
		}
	}
	if !pull.InLinkedRepository {
		age += ", not in the linked repository"
	}
	return age
}

func pullRequestBranches(pull client.SyncedPullRequest) string {
	if pull.HeadRef == "" && pull.BaseRef == "" {
		return "-"
	}
	branches := pull.HeadRef + " → " + pull.BaseRef
	if pull.HeadFromFork {
		branches += " (from a fork)"
	}
	return branches
}

func (p *Printer) IssueImport(got client.IssueImport) error {
	if got.NeedsConfirmation == nil {
		got.NeedsConfirmation = []int64{}
	}
	facts := []string{"Imported " + counted(got.Imported, "issue") + " of " + got.Repository + " into the Backlog of board " + got.Board}
	if got.AlreadyImported > 0 {
		facts = append(facts, "Skipped "+counted(got.AlreadyImported, "issue")+" already linked by a ticket")
	}
	if left := len(got.NeedsConfirmation); left > 0 {
		numbers := make([]string, 0, left)
		for _, number := range got.NeedsConfirmation {
			numbers = append(numbers, fmt.Sprintf("#%d", number))
		}
		facts = append(facts, "Left out "+counted(int64(left), "issue")+" that may contain a credential: "+strings.Join(numbers, ", "),
			"To import such issues too, check them on GitHub and run the command again with --confirm-possible-secret")
	}
	if !got.Complete {
		facts = append(facts, "NOT COMPLETE: the import stopped early, because the instance's GitHub budget is down to its reserve",
			"Run the command again later for the rest; issues that have a ticket are skipped")
	}
	var text strings.Builder
	for _, fact := range facts {
		text.WriteString(line(fact) + "\n")
	}
	return p.result(text.String(), got)
}
