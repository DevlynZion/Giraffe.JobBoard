package repoinit

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const sectionVersion = "v1"

var (
	ErrMarkers = errors.New("the jobboard section markers are damaged")
	ErrNotText = errors.New("the file is not UTF-8 text")
)

type section struct {
	start, end int
	body       string
}

func findSection(name, text string) (section, bool, error) {
	style, err := commentStyleOf(name)
	if err != nil || style.json {
		return section{}, false, err
	}
	damaged := func(line int, reason string) error {
		return fmt.Errorf("%w: %s line %d: %s; repair or delete the markers by hand", ErrMarkers, name, line, reason)
	}
	var (
		found             section
		opened, closed    bool
		number, bodyStart int
		offset            int
	)
	for line := range strings.Lines(text) {
		number++
		start := offset
		offset += len(line)
		if number == 1 && strings.HasPrefix(line, byteOrder) {
			line = line[len(byteOrder):]
			start += len(byteOrder)
		}
		content := strings.TrimRight(line, "\r\n")
		match := style.marker.FindStringSubmatch(content)
		switch {
		case match == nil:
		case match[1] == "begin" && (opened || closed):
			return section{}, false, damaged(number, "a second section begins")
		case match[1] == "begin" && match[2] != sectionVersion:
			return section{}, false, damaged(number, "the section version is not "+sectionVersion)
		case match[1] == "begin":
			opened, found.start, bodyStart = true, start, offset
		case !opened:
			return section{}, false, damaged(number, "a section ends that never began")
		default:
			opened, closed = false, true
			found.end = start + len(content)
			found.body = toLF(text[bodyStart:start])
		}
	}
	if opened {
		return section{}, false, damaged(number, "the section never ends")
	}
	return found, closed, nil
}

func upsertSection(name, text, body string) (string, error) {
	style, err := commentStyleOf(name)
	if err != nil {
		return "", err
	}
	found, ok, err := findSection(name, text)
	if err != nil {
		return "", err
	}
	eol := lineEnding(text)
	block := style.open + "jobboard:begin " + sectionVersion + style.end + "\n" + body + style.open + "jobboard:end" + style.end
	if eol == "\r\n" {
		block = toCRLF(block)
	}
	switch {
	case ok:
		return text[:found.start] + block + text[found.end:], nil
	case text == "" || text == byteOrder:
		return text + block, nil
	case strings.HasSuffix(text, "\n"):
		return text + block + eol, nil
	default:
		return text + eol + block, nil
	}
}

func cutSection(text string, s section) string {
	before, after := text[:s.start], text[s.end:]
	if after == "" {
		return strings.TrimSuffix(before, lineEnding(text[s.start:s.end]))
	}
	if rest, ok := strings.CutPrefix(after, "\r\n"); ok {
		return before + rest
	}
	return before + strings.TrimPrefix(after, "\n")
}

func lineEnding(text string) string {
	if crlf := strings.Count(text, "\r\n"); crlf > strings.Count(text, "\n")-crlf {
		return "\r\n"
	}
	return "\n"
}

func isText(content []byte) bool {
	return utf8.Valid(content) && !strings.ContainsRune(string(content), 0)
}
