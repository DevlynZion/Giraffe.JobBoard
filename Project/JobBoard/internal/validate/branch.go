package validate

import (
	"strings"
	"unicode/utf8"
)

func BranchName(field, name string) error {
	if name == "" {
		return invalid(field, "must not be empty")
	}
	if len(name) > MaxBranchNameBytes {
		return tooLarge(field, MaxBranchNameBytes, "bytes")
	}
	if !utf8.ValidString(name) {
		return invalid(field, "must be valid UTF-8")
	}
	if reason := branchNameProblem(name); reason != "" {
		return invalid(field, "not a valid Git branch name: "+reason)
	}
	return nil
}

func branchNameProblem(name string) string {
	switch {
	case name == "@":
		return `must not be "@"`
	case name == "HEAD":
		return `must not be "HEAD"`
	case strings.HasPrefix(name, "-"):
		return `must not start with "-"`
	case strings.HasSuffix(name, "/"):
		return `must not end with "/"`
	case strings.HasSuffix(name, "."):
		return `must not end with "."`
	case strings.Contains(name, ".."):
		return `must not contain ".."`
	case strings.Contains(name, "@{"):
		return `must not contain "@{"`
	}
	for _, r := range name {
		switch {
		case r < 0x20 || r == 0x7f:
			return "must not contain control characters"
		case r == ' ':
			return "must not contain spaces"
		case strings.ContainsRune(`~^:?*[\`, r):
			return "must not contain " + `"` + string(r) + `"`
		}
	}
	for _, component := range strings.Split(name, "/") {
		switch {
		case component == "":
			return `must not start with "/" or contain "//"`
		case strings.HasPrefix(component, "."):
			return `no part may start with "."`
		case strings.HasSuffix(component, ".lock"):
			return `no part may end with ".lock"`
		}
	}
	return ""
}
