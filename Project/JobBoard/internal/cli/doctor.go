package cli

import (
	"bufio"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

type checkStatus string

const (
	checkOK      checkStatus = "ok"
	checkWarning checkStatus = "warning"
	checkFailed  checkStatus = "failed"
)

type checkResult struct {
	Name       string      `json:"name"`
	Status     checkStatus `json:"status"`
	Message    string      `json:"message"`
	Suggestion string      `json:"suggestion,omitempty"`
	Fixable    bool        `json:"fixable"`
	Fixed      bool        `json:"fixed"`

	question string
	fix      func(context.Context) error
}

type doctorData struct {
	Result checkStatus   `json:"result"`
	Checks []checkResult `json:"checks"`
}

type doctor struct {
	*app
	in       *bufio.Reader
	store    *client.InstanceStore
	instance client.Instance
	reached  *client.Client
	record   identity.Record
	signedIn *client.Client
	me       client.Identity
	actedAs  string
}

type doctorCheck struct {
	name string
	run  func(context.Context) checkResult
}

func newDoctorCommand(a *app) *cobra.Command {
	var fix bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check everything this repository's JobBoard setup needs, and offer to fix it",
		Long: "Check the instance, the client version, this worktree's agent, the sign-in, the board, the enrollment\n" +
			"credential, the agent integration and the heartbeat helper, and print one line for each. Nothing is\n" +
			"changed without --fix, which asks before each fix. The command succeeds only when every check passes.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if fix && !a.interactive() {
				return invalidInput("fix", "--fix asks before each fix, so it needs a terminal")
			}
			if _, err := a.givenBoard(); err != nil {
				return err
			}
			defer func() { a.connected = nil }()
			d := &doctor{app: a, in: bufio.NewReader(cmd.InOrStdin())}
			return d.report(d.examine(cmd.Context(), fix), fix)
		},
	}
	cmd.Flags().BoolVar(&fix, "fix", false, "offer to fix what can be fixed, asking each time")
	return cmd
}

func (d *doctor) checks() []doctorCheck {
	return []doctorCheck{
		{"instance", d.checkInstance},
		{"client_version", d.checkVersion},
		{"worktree_identity", d.checkWorktree},
		{"sign_in", d.checkSignIn},
		{"board", d.checkBoard},
		{"enrollment_credential", d.checkEnrollment},
		{"integration_files", d.checkIntegration},
		{"heartbeat_helper", d.checkHeartbeat},
	}
}

func (d *doctor) examine(ctx context.Context, fix bool) []checkResult {
	var results []checkResult
	for _, check := range d.checks() {
		result := check.run(ctx)
		result.Name = check.name
		if fix && result.fix != nil && d.offer(result) {
			if err := result.fix(ctx); err != nil {
				d.out.Warning("not fixed: " + err.Error())
			} else {
				result = check.run(ctx)
				result.Name, result.Fixed = check.name, result.Status == checkOK
			}
		}
		result.Fixable = result.fix != nil
		results = append(results, result)
	}
	return results
}

func (d *doctor) offer(result checkResult) bool {
	d.out.Prompt(d.line(result) + "\n")
	return d.ask(result.question)
}

func (d *doctor) ask(question string) bool {
	return d.app.ask(d.in, question)
}

func (a *app) ask(in *bufio.Reader, question string) bool {
	a.out.Ask(question)
	answer, _ := in.ReadString('\n')
	return slices.Contains([]string{"y", "yes"}, strings.ToLower(strings.TrimSpace(answer)))
}

func (d *doctor) report(results []checkResult, fixing bool) error {
	text, data, problem := d.summary(results, fixing)
	if problem != nil {
		return d.out.As(d.actedAs).Failed(text, data, problem)
	}
	return d.out.As(d.actedAs).Message(text, data)
}

func (d *doctor) summary(results []checkResult, fixing bool) (text string, data doctorData, problem error) {
	data = doctorData{Result: checkOK, Checks: results}
	var lines []string
	open, fixable := 0, 0
	for _, r := range results {
		lines = append(lines, d.line(r))
		if r.Status == checkOK {
			continue
		}
		open++
		if r.Fixable {
			fixable++
		}
		if data.Result != checkFailed {
			data.Result = r.Status
		}
	}
	if open == 0 {
		return strings.Join(append(lines, fmt.Sprintf("%s all %d checks passed", d.mark(checkOK), len(results))), "\n"), data, nil
	}
	verb := "need"
	if open == 1 {
		verb = "needs"
	}
	summary := fmt.Sprintf("%d of %d checks %s attention", open, len(results), verb)
	overall := d.mark(data.Result) + " " + summary
	if fixable > 0 && !fixing {
		overall += fmt.Sprintf("; \"jobboard doctor --fix\" offers to fix %d", fixable)
	}
	return strings.Join(append(lines, overall), "\n"), data, &client.Error{Code: contract.SetupProblem, Message: summary}
}

func (d *doctor) line(r checkResult) string {
	text := d.mark(r.Status) + " " + strings.ReplaceAll(r.Name, "_", " ") + ": " + sanitize.Line(r.Message)
	if r.Suggestion != "" {
		text += "; " + sanitize.Line(r.Suggestion)
	}
	return text
}

func (d *doctor) mark(status checkStatus) string {
	switch {
	case status == checkWarning:
		return "!"
	case status == checkOK && d.out.ASCII:
		return "ok"
	case status == checkOK:
		return "✓"
	case d.out.ASCII:
		return "x"
	}
	return "✗"
}

func passed(message string) checkResult {
	return checkResult{Status: checkOK, Message: message}
}

func attention(message, suggestion string) checkResult {
	return checkResult{Status: checkWarning, Message: message, Suggestion: suggestion}
}

func failing(message, suggestion string) checkResult {
	return checkResult{Status: checkFailed, Message: message, Suggestion: suggestion}
}

func unchecked(reason string) checkResult {
	return attention("not checked: "+reason, "")
}

func (r checkResult) fixedBy(question string, fix func(context.Context) error) checkResult {
	r.question, r.fix = question, fix
	return r
}
