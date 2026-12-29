package validate

import (
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

func TestGitHubRepository(t *testing.T) {
	for _, c := range []struct{ owner, name, field string }{
		{"DevlynZion", "Giraffe.JobBoard", ""},
		{"dev_corp", ".github", ""},
		{"o", strings.Repeat("r", 100), ""},
		{"", "r", "owner"},
		{"-o", "r", "owner"},
		{"o/x", "r", "owner"},
		{strings.Repeat("o", 40), "r", "owner"},
		{"o", "", "name"},
		{"o", ".", "name"},
		{"o", "..", "name"},
		{"o", "r/x", "name"},
		{"o", "r?x=1", "name"},
		{"o", "r\n", "name"},
		{"o", strings.Repeat("r", 101), "name"},
	} {
		err := GitHubRepository(c.owner, c.name)
		if c.field == "" {
			expect(t, err, nil, "")
			continue
		}
		expect(t, err, errs.ErrInvalidInput, c.field)
	}
}
