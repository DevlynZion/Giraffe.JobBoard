package validate

import "regexp"

const (
	ownerPattern      = `[A-Za-z0-9][A-Za-z0-9_-]{0,38}`
	repositoryPattern = `[A-Za-z0-9._-]{1,100}`
)

var (
	ownerOnly      = regexp.MustCompile(`^` + ownerPattern + `$`)
	repositoryOnly = regexp.MustCompile(`^` + repositoryPattern + `$`)
)

func GitHubRepository(owner, name string) error {
	if !ownerOnly.MatchString(owner) {
		return invalid("owner", "must be the name of a GitHub user or organization")
	}
	if !repositoryOnly.MatchString(name) || name == "." || name == ".." {
		return invalid("name", "must be the name of a GitHub repository, without its owner")
	}
	return nil
}
