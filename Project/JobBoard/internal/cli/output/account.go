package output

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func (p *Printer) Accounts(accounts []client.Account) error {
	return printList(p, "account", client.Page[client.Account]{Items: accounts}, func(a client.Account) []string {
		state := a.State
		if a.State == client.AccountDisabled {
			state += " " + stamp(a.DisabledAt)
			if a.DisabledBy != "" {
				state += " by " + a.DisabledBy
			}
		}
		var content []string
		if a.DisplayName != "" && a.DisplayName != a.Name {
			content = append(content, a.DisplayName)
		}
		if a.DisabledReason != "" {
			content = append(content, "reason: "+a.DisabledReason)
		}
		return []string{a.Name, a.Kind, state, lastActive(a.LastActiveAt), orDash(strings.Join(content, ", "))}
	})
}

func (p *Printer) Tokens(tokens []client.APIToken) error {
	return printList(p, "token", client.Page[client.APIToken]{Items: tokens}, func(t client.APIToken) []string {
		return []string{
			fmt.Sprint(t.ID),
			"ends in " + t.Hint,
			"created " + stamp(t.CreatedAt),
			sinceOr("last used ", t.LastUsedAt, "never used"),
			sinceOr("expires ", t.ExpiresAt, "never expires"),
			orDash(t.Label),
		}
	})
}

func (p *Printer) EnrollmentCredentials(credentials []client.EnrollmentCredential) error {
	data := listOf(client.Page[client.EnrollmentCredential]{Items: credentials})
	if len(data.Items) == 0 {
		return p.result("No enrollment credentials.\n", data)
	}
	rows := make([][]string, 0, len(data.Items))
	for _, c := range data.Items {
		rows = append(rows, []string{
			fmt.Sprint(c.ID),
			c.Status,
			fmt.Sprintf("%d of %d uses", c.UseCount, c.MaxUses),
			"expires " + stamp(c.ExpiresAt),
			"created by " + orDash(c.CreatedBy),
		})
	}
	return p.result(tableText("", rows), data)
}

func (p *Printer) CleanUpPreview(preview client.CleanUpPreview) error {
	if preview.Accounts == nil {
		preview.Accounts = []client.UnusedAccount{}
	}
	return p.result(CleanUpText(preview), preview)
}

func CleanUpText(preview client.CleanUpPreview) string {
	switch len(preview.Accounts) {
	case 0:
		return "No agent account is " + line(preview.Reason) + "\n"
	case 1:
		return "1 agent account is " + unusedTable(preview)
	}
	return fmt.Sprintf("%d agent accounts are ", len(preview.Accounts)) + unusedTable(preview)
}

func unusedTable(preview client.CleanUpPreview) string {
	rows := make([][]string, 0, len(preview.Accounts))
	for _, a := range preview.Accounts {
		rows = append(rows, []string{a.Name, lastActive(a.LastActiveAt)})
	}
	text := line(preview.Reason) + ":\n" + tableText(indent, rows)
	if preview.More {
		text += "More are unused; they follow after this clean-up\n"
	}
	return text
}

func tableText(before string, rows [][]string) string {
	var b strings.Builder
	table := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	for _, row := range rows {
		cells := make([]string, 0, len(row))
		for _, cell := range row {
			cells = append(cells, line(cell))
		}
		_, _ = fmt.Fprintln(table, before+strings.Join(cells, "\t"))
	}
	_ = table.Flush()
	return b.String()
}

func lastActive(at time.Time) string {
	return sinceOr("last active ", at, "never active")
}

func sinceOr(what string, at time.Time, never string) string {
	if at.IsZero() {
		return never
	}
	return what + stamp(at)
}

func orDash(text string) string {
	if text == "" {
		return "-"
	}
	return text
}
