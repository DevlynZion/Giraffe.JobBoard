package repoinit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

const (
	headerFormat = `Managed by JobBoard %s — do not edit; run "jobboard repo upgrade" (sha256:%s)`
	byteOrder    = "\ufeff"
)

var (
	headerPattern  = regexp.MustCompile(`Managed by JobBoard (\S+) — do not edit; run \\?"jobboard repo upgrade\\?" \(sha256:[0-9a-f]{64}\)`)
	versionPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]*$`)
)

type commentStyle struct {
	open, end string
	json      bool
	marker    *regexp.Regexp
}

var (
	markupStyle = newCommentStyle("<!-- ", " -->")
	hashStyle   = newCommentStyle("# ", "")
	slashStyle  = newCommentStyle("// ", "")
	batchStyle  = newCommentStyle(":: ", "")
	jsonStyle   = commentStyle{json: true}
)

func newCommentStyle(open, end string) commentStyle {
	return commentStyle{open: open, end: end, marker: regexp.MustCompile(
		`^\s*` + regexp.QuoteMeta(strings.TrimSpace(open)) + `\s*jobboard:(begin|end)(?:\s+(.*?))?\s*` + regexp.QuoteMeta(strings.TrimSpace(end)) + `\s*$`)}
}

func commentStyleOf(name string) (commentStyle, error) {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown", ".mdc", ".html":
		return markupStyle, nil
	case ".sh", ".bash", ".zsh", ".ps1", ".psm1", ".py", ".toml", ".yml", ".yaml", ".conf", ".gitignore", ".gitattributes":
		return hashStyle, nil
	case ".js", ".mjs", ".cjs", ".ts":
		return slashStyle, nil
	case ".cmd", ".bat":
		return batchStyle, nil
	case ".json":
		return jsonStyle, nil
	}
	return commentStyle{}, errors.New("no comment syntax is known for this kind of file")
}

func seal(name, body, version string) (string, error) {
	style, err := commentStyleOf(name)
	if err != nil {
		return "", err
	}
	header := fmt.Sprintf(headerFormat, version, hashOf(body))
	if style.json {
		rest, ok := strings.CutPrefix(body, "{\n")
		quoted, err := json.Marshal(header)
		if err != nil {
			return "", err
		}
		sealed := "{\n  \"managed_by\": " + string(quoted) + ",\n" + rest
		if !ok || !json.Valid([]byte(sealed)) {
			return "", errors.New("a managed JSON file must be an object with members, opened on a line of its own")
		}
		return sealed, nil
	}
	first, rest, _ := strings.Cut(body, "\n")
	switch {
	case strings.HasPrefix(first, "#!"):
	case first == "---" && style.open == markupStyle.open:
		style = hashStyle
	default:
		return style.open + header + style.end + "\n" + body, nil
	}
	return first + "\n" + style.open + header + style.end + "\n" + rest, nil
}

func inspect(name, text string) (managed, intact bool) {
	lines := strings.SplitAfterN(text, "\n", 3)
	for i, line := range lines[:min(2, len(lines))] {
		match := headerPattern.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		body := strings.Join(lines[:i], "") + strings.Join(lines[i+1:], "")
		sealed, err := seal(name, body, match[1])
		return true, err == nil && sealed == text
	}
	return false, false
}

func hashOf(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}
