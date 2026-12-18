package markdown

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

var (
	tagPattern       = regexp.MustCompile(`^<(/?)([a-z][a-z0-9]*)((?:\s+[a-z-]+(?:="[^"<>]*")?)*)\s*/?>`)
	attributePattern = regexp.MustCompile(`([a-z-]+)(?:="([^"]*)")?`)
	styleValue       = regexp.MustCompile(`^text-align:(left|center|right)$`)
	classValue       = regexp.MustCompile(`^language-[^"<>]*$`)
)

var allowedTags = map[string]bool{
	"p": true, "a": true, "em": true, "strong": true, "code": true, "pre": true,
	"ul": true, "ol": true, "li": true, "blockquote": true, "hr": true, "br": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"table": true, "thead": true, "tbody": true, "tr": true, "th": true, "td": true,
	"del": true, "input": true,
}

func checkSafeHTML(out string) error {
	if strings.Contains(strings.ToLower(out), "<script") {
		return fmt.Errorf("contains <script")
	}
	for i := 0; i < len(out); i++ {
		if out[i] != '<' {
			continue
		}
		m := tagPattern.FindStringSubmatch(out[i:])
		if m == nil {
			return fmt.Errorf("unrecognised markup at %d: %.40q", i, out[i:])
		}
		tag := m[2]
		if !allowedTags[tag] {
			return fmt.Errorf("tag <%s> not allowed", tag)
		}
		for _, a := range attributePattern.FindAllStringSubmatch(m[3], -1) {
			if err := checkAttribute(tag, a[1], a[2]); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkAttribute(tag, name, value string) error {
	switch {
	case tag == "a" && name == "href":
		lower := strings.ToLower(value)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			return fmt.Errorf("href %q is not http or https", value)
		}
	case tag == "a" && name == "rel":
		if value != linkRel {
			return fmt.Errorf("rel %q", value)
		}
	case tag == "a" && name == "title":
	case (tag == "th" || tag == "td") && name == "style":
		if !styleValue.MatchString(value) {
			return fmt.Errorf("style %q", value)
		}
	case tag == "code" && name == "class":
		if !classValue.MatchString(value) {
			return fmt.Errorf("class %q", value)
		}
	case tag == "ol" && name == "start":
	case tag == "input" && (name == "checked" || name == "disabled" || name == "type"):
		if name == "type" && value != "checkbox" {
			return fmt.Errorf("input type %q", value)
		}
	default:
		return fmt.Errorf("attribute %s on <%s> not allowed", name, tag)
	}
	return nil
}

func TestCheckSafeHTMLRejectsUnsafeMarkup(t *testing.T) {
	for _, bad := range []string{
		`<script>x</script>`,
		`<img src=x onerror=alert(1)>`,
		`<p onclick="x">a</p>`,
		`<a href="javascript:alert(1)" rel="noopener noreferrer nofollow">x</a>`,
		`<a href="/relative" rel="noopener noreferrer nofollow">x</a>`,
		`<a href="https://e.example">x</a> <div>`,
		`<iframe src="https://e.example">`,
		`<p>a < b</p>`,
	} {
		if checkSafeHTML(bad) == nil {
			t.Errorf("checkSafeHTML accepted %q", bad)
		}
	}
}

func FuzzRender(f *testing.F) {
	f.Fuzz(func(t *testing.T, src string) {
		out := string(NewRenderer(0).Render(src))
		if err := checkSafeHTML(out); err != nil {
			t.Fatalf("unsafe output for %q: %v\n%s", src, err, out)
		}
	})
}
