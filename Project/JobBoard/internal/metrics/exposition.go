package metrics

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

const ContentType = "text/plain; version=0.0.4; charset=utf-8"

var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

type exposition struct {
	text []byte
}

func (r Report) WriteText(w io.Writer) error {
	var e exposition
	e.family("jobboard_requests_total", "counter", "HTTP requests answered, by route class.")
	for _, c := range r.Requests {
		e.sample("jobboard_requests_total", count(c.Requests), "class", string(c.Class))
	}
	e.family("jobboard_request_errors_total", "counter", "HTTP requests answered with an error status, by route class and kind (client is 4xx, server is 5xx).")
	for _, c := range r.Requests {
		e.sample("jobboard_request_errors_total", count(c.ClientErrors), "class", string(c.Class), "kind", "client")
		e.sample("jobboard_request_errors_total", count(c.ServerErrors), "class", string(c.Class), "kind", "server")
	}
	e.single("jobboard_claim_next_waiting", "gauge", "Claim-next requests waiting for work.", strconv.Itoa(r.ClaimNextWaiting))
	e.answerTimes(r.ClaimNext)
	e.single("jobboard_lost_claim_races_total", "counter", "Attempts to claim a ticket that was already claimed.", count(r.LostClaimRaces))
	e.single("jobboard_stale_claims_total", "counter", "Claims and review claims that went stale.", count(r.StaleClaims))
	e.single("jobboard_stale_claims_last_hour", "gauge", "Claims and review claims that went stale in the last hour.", count(r.StaleClaimsLastHour))
	e.single("jobboard_review_tickets", "gauge", "Tickets in Review.", strconv.FormatInt(r.Review.Waiting, 10))
	e.single("jobboard_review_oldest_age_seconds", "gauge", "Time since the ticket that is longest in Review entered it, 0 without one.", seconds(r.ReviewOldestAge()))
	e.single("jobboard_enrollments_total", "counter", "Agents enrolled.", count(r.Enrollments))
	e.single("jobboard_failed_sign_ins_total", "counter", "Rejected credentials: passkeys, tokens, web sessions, sign-in, join and enrollment secrets.", count(r.FailedSignIns))
	if r.GitHub != nil {
		e.single("jobboard_github_budget_remaining", "gauge", "GitHub API requests left until the limit resets.", strconv.FormatInt(r.GitHub.Remaining, 10))
	}
	if !r.LastBackup.IsZero() {
		e.single("jobboard_last_backup_age_seconds", "gauge", "Time since the last successful backup started.", seconds(r.LastBackupAge()))
	}
	e.family("jobboard_client_version_tokens", "gauge", "Valid API tokens by the client version that last used them.")
	for _, v := range r.ClientVersions {
		e.sample("jobboard_client_version_tokens", strconv.FormatInt(v.Tokens, 10), "version", v.Version)
	}
	_, err := w.Write(e.text)
	return err
}

func (r Report) ReviewOldestAge() time.Duration {
	return r.age(r.Review.Oldest)
}

func (r Report) LastBackupAge() time.Duration {
	return r.age(r.LastBackup)
}

func (r Report) age(since time.Time) time.Duration {
	if since.IsZero() {
		return 0
	}
	return max(r.At.Sub(since), 0)
}

func (e *exposition) answerTimes(a AnswerTimes) {
	const name = "jobboard_claim_next_answer_seconds"
	e.family(name, "histogram", "Time to answer claim-next, without the time spent waiting for work.")
	for _, b := range a.Buckets {
		e.sample(name+"_bucket", count(b.Count), "le", seconds(b.UpTo))
	}
	e.sample(name+"_bucket", count(a.Count), "le", "+Inf")
	e.sample(name+"_sum", seconds(a.Sum))
	e.sample(name+"_count", count(a.Count))
}

func (e *exposition) single(name, kind, help, value string) {
	e.family(name, kind, help)
	e.sample(name, value)
}

func (e *exposition) family(name, kind, help string) {
	e.text = fmt.Appendf(e.text, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
}

func (e *exposition) sample(name, value string, labels ...string) {
	e.text = append(e.text, name...)
	for i := 0; i+1 < len(labels); i += 2 {
		separator := ","
		if i == 0 {
			separator = "{"
		}
		e.text = fmt.Appendf(e.text, `%s%s="%s"`, separator, labels[i], labelEscaper.Replace(labels[i+1]))
	}
	if len(labels) > 0 {
		e.text = append(e.text, '}')
	}
	e.text = append(e.text, " "+value+"\n"...)
}

func count(n uint64) string {
	return strconv.FormatUint(n, 10)
}

func seconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'g', -1, 64)
}
