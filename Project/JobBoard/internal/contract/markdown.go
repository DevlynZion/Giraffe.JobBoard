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
	return b.String()
}
