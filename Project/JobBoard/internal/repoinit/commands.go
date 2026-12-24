package repoinit

import (
	"fmt"
	"maps"
	"strings"
	"text/template"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

var commands = map[string]string{
	"Approve":          "jobboard approve",
	"BoardShow":        "jobboard board show",
	"Claim":            "jobboard claim",
	"ClaimNext":        "jobboard claim-next --wait 90s",
	"ClaimNextMine":    "jobboard claim-next --wait 90s --only-mine",
	"Comment":          "jobboard comment",
	"Connect":          "jobboard connect",
	"Contract":         "jobboard contract",
	"Enroll":           "jobboard enroll",
	"EnrollmentCreate": "jobboard enrollment create --save",
	"Heartbeat":        "jobboard heartbeat",
	"LinkAdd":          "jobboard link add",
	"List":             "jobboard list",
	"Release":          "jobboard release",
	"RepoRemove":       "jobboard repo remove",
	"RepoUpgrade":      "jobboard repo upgrade",
	"RequestChanges":   "jobboard request-changes",
	"Review":           "jobboard review",
	"ReviewNext":       "jobboard review-next --wait 90s",
	"Show":             "jobboard show",
	"WhoAmI":           "jobboard whoami",
}

func Commands() map[string]string {
	return maps.Clone(commands)
}

func render(name, content string) (string, error) {
	t, err := template.New(name).
		Option("missingkey=error").
		Funcs(template.FuncMap{"exit": exitCode}).
		Parse(content)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	if err := t.Execute(&out, commands); err != nil {
		return "", err
	}
	return out.String(), nil
}

func exitCode(code string) (int, error) {
	entry, ok := contract.Lookup(contract.Code(code))
	if !ok {
		return 0, fmt.Errorf("%q is not an error code of the contract", code)
	}
	return entry.ExitCode, nil
}
