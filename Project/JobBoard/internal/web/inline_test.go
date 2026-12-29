package web

import (
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

var inlineCode = map[string]*regexp.Regexp{
	"event handler":  regexp.MustCompile(`(?i)<[^>]*\s(on[a-z]+|hx-on[^\s=>]*|data-hx-on[^\s=>]*)\s*=`),
	"style":          regexp.MustCompile(`(?i)<style|<[^>]*\sstyle\s*=`),
	"javascript URL": regexp.MustCompile(`(?i)["'=]\s*(javascript|js):`),
	"trigger filter": regexp.MustCompile(`(?i)hx-trigger\s*=\s*["'][^"']*\[`),
}

var (
	scriptTag      = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script>`)
	scriptFromHere = regexp.MustCompile(`\ssrc="(/assets/[^"]+|\{\{asset "[^"]+"\}\})"`)
)

func inlineProblems(html string) []string {
	var out []string
	for name, pattern := range inlineCode {
		if m := pattern.FindString(html); m != "" {
			out = append(out, name+": "+m)
		}
	}
	tags := scriptTag.FindAllStringSubmatch(html, -1)
	for _, m := range tags {
		if strings.TrimSpace(m[2]) != "" || !scriptFromHere.MatchString(m[1]) {
			out = append(out, "script: "+m[0])
		}
	}
	if opened := strings.Count(strings.ToLower(html), "<script"); opened != len(tags) {
		out = append(out, "unclosed script")
	}
	return out
}

func TestInlineCodeIsFound(t *testing.T) {
	for _, bad := range []string{
		`<script>alert(1)</script>`,
		`<script src="https://example.com/x.js"></script>`,
		`<SCRIPT src="/assets/a.js">x</SCRIPT>`,
		`<script src="/assets/a.js">`,
		`<button onclick="x()">`,
		`<button hx-on:click="x()">`,
		`<p style="color:red">`,
		`<style>p{}</style>`,
		`<a href="javascript:x()">`,
		`<div hx-vals='js:{a:1}'>`,
		`<div hx-trigger="click[ctrlKey]">`,
	} {
		if len(inlineProblems(bad)) == 0 {
			t.Errorf("%s was not found", bad)
		}
	}
	if got := inlineProblems(`<script src="/assets/a.js" defer></script><p>on = 1</p>`); len(got) != 0 {
		t.Errorf("clean HTML: %v", got)
	}
}

func TestNoInlineScriptsInRenderedPages(t *testing.T) {
	f := newFixture(t, failingRoute)
	for name, got := range map[string]answer{
		"home":     f.get("/"),
		"epics":    f.get("/boards/GJ/epics"),
		"epic":     f.get("/epics/" + f.addEpic(1, "<script>x</script>")),
		"lanes":    f.get("/boards/GJ?group=epic"),
		"fragment": f.get("/fragments/boards"),
		"error":    f.get("/test/fail/missing"),
		"sign-in":  f.call(http.MethodGet, "/signin", "", nil),
		"join":     f.call(http.MethodGet, "/join?code=%22%3E%3Cscript%3Ex", "", nil),
		"recover":  f.call(http.MethodGet, "/recover?code=x", "", nil),
		"passkeys": f.get("/account/passkeys"),
		"board":    f.get("/boards/GJ"),
		"archive":  f.get("/boards/GJ/archive"),
		"activity": f.get("/boards/GJ/activity"),
		"cards":    f.get("/boards/GJ/cards?id=GJ-42"),
		"ticket":   f.get("/tickets/" + f.fullTicket().Ref),
		"approval": f.get("/cli-signin/" + f.startCLISignIn("<script>x</script>").ID),
		"step-up":  f.get("/step-up/" + f.requestStepUp(f.alice(), "board.create", map[string]string{"name": "<script>x</script>"}, "<script>x</script>")),
	} {
		if got.body == "" {
			t.Errorf("%s is empty", name)
		}
		if problems := inlineProblems(got.body); len(problems) != 0 {
			t.Errorf("%s: %v", name, problems)
		}
	}
}

func TestNoInlineScriptsInTemplates(t *testing.T) {
	seen := 0
	err := fs.WalkDir(templateFiles, "templates", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		seen++
		raw, err := fs.ReadFile(templateFiles, name)
		if err != nil {
			return err
		}
		if problems := inlineProblems(string(raw)); len(problems) != 0 {
			t.Errorf("%s: %v", name, problems)
		}
		return nil
	})
	if err != nil || seen == 0 {
		t.Fatalf("walked %d templates: %v", seen, err)
	}
}
