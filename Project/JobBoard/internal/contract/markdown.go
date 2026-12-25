package contract

import (
	"fmt"
	"strings"
)

func Markdown() string {
	var b strings.Builder
	b.WriteString("# Giraffe.JobBoard — Contract\n\n")
	b.WriteString("Generated from `Project/JobBoard/internal/contract`. Do not edit by hand: change the Go table and run\n")
	b.WriteString("`go test ./internal/contract -update` from `Project/JobBoard`.\n\n")
	fmt.Fprintf(&b, "Contract version: **%s**\n\n", ContractVersion)
	b.WriteString("This is the published, versioned contract of Design §11.1: the error codes the API returns and the\n")
	b.WriteString("exit codes the CLI exits with. Codes are append-only. Changing a code's meaning, HTTP status or exit\n")
	b.WriteString("code, or removing one, requires a new contract version.\n\n")
	b.WriteString("- Exit code 0 means success.\n")
	fmt.Fprintf(&b, "- Exit code %d means an unexpected error or a usage error (bad flags or arguments).\n", ExitUnexpected)
	b.WriteString("- Every other exit code is listed below and never reused.\n")
	b.WriteString("- Source `client` codes are raised by the CLI itself; the instance never returns them.\n\n")
	b.WriteString("## Error codes\n\n")
	b.WriteString("| Code | HTTP status | Exit code | Source | Meaning |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, e := range table {
		fmt.Fprintf(&b, "| `%s` | %d | %d | %s | %s |\n", e.Code, e.HTTPStatus, e.ExitCode, e.Source, e.Description)
	}
	b.WriteString("\n## JSON output\n\n")
	b.WriteString("With `--json` a command prints exactly one JSON object on one line of standard output. Notices go to\n")
	b.WriteString("standard error. New fields may appear; removing or changing one requires a new contract version.\n\n")
	fmt.Fprintf(&b, "- Success: `{\"contract\":\"%s\",\"ok\":true,\"acted_as\":\"<account>\",\"data\":…}`. `acted_as` is present when the\n", ContractVersion)
	b.WriteString("  command changed data on an instance through an account. A list has `data.items` and, when there is\n  more, `data.next_cursor`.\n")
	fmt.Fprintf(&b, "- Failure: `{\"contract\":\"%s\",\"ok\":false,\"error\":{\"code\":…,\"message\":…,\"details\":{…}}}`. `code` is a code of\n", ContractVersion)
	fmt.Fprintf(&b, "  the table above, or `%s` for exit code %d. `details.request_key` is the key a write was sent with.\n", Unexpected, ExitUnexpected)
	fmt.Fprintf(&b, "  A code from a newer instance that this CLI does not know is passed on, with exit code %d.\n", ExitUnexpected)
	fmt.Fprintf(&b, "- When the checks of `jobboard doctor` do not pass, the failure also has `data`, with one object per check in\n  `data.checks`; its `error.code` is `%s`. `jobboard init` ends with the same checks, so it can fail the same way\n  after it has set up the repository, and it also has `data` when only its commit failed. No other failure has `data`.\n", SetupProblem)
	b.WriteString("- Control and bidirectional formatting characters inside strings are written as `\\u` escapes.\n")
	b.WriteString("- `--help`, `help` and `completion <shell>` print text, also with `--json`.\n")
	return b.String()
}
