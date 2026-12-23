package repoinit

import (
	"testing"
	"testing/fstest"
)

func TestLoadTemplates(t *testing.T) {
	templates, err := LoadTemplates(fstest.MapFS{
		"claude/files/.claude/a/SKILL.md.tmpl": {Data: []byte("a\n")},
		"common/sections/.gitignore.tmpl":      {Data: []byte("b\n")},
	})
	if err != nil || len(templates) != 2 {
		t.Fatalf("%+v, %v", templates, err)
	}
	if want := (Template{Product: "claude", Path: ".claude/a/SKILL.md", Content: "a\n"}); templates[0] != want {
		t.Errorf("got %+v, want %+v", templates[0], want)
	}
	if want := (Template{Product: CommonProduct, Path: ".gitignore", Kind: KindSection, Content: "b\n"}); templates[1] != want {
		t.Errorf("got %+v, want %+v", templates[1], want)
	}
	for name, content := range map[string]string{
		"common/files/a.md":                       "no suffix",
		"common/a.md.tmpl":                        "no kind",
		"common/files/a.png.tmpl":                 "no comment syntax",
		"common/files/a.md.tmpl":                  " \n",
		"common/files/b.md.tmpl":                  "\xff",
		"common/files/a.json.tmpl":                "{}",
		"common/files/b.json.tmpl":                "[\n]\n",
		"common/sections/a.json.tmpl":             "{\n\"a\": 1\n}\n",
		"common/sections/a.md.tmpl":               "x\n<!-- jobboard:end -->\n",
		"common/files/.git/hooks/a.sh.tmpl":       "x",
		"common/files/.jobboard/config.json.tmpl": "{\n\"a\": 1\n}\n",
		"Common Product/files/a.md.tmpl":          "x",
	} {
		if _, err := LoadTemplates(fstest.MapFS{name: {Data: []byte(content)}}); err == nil {
			t.Errorf("%s with %q: no error", name, content)
		}
	}
	if _, err := LoadTemplates(fstest.MapFS{"a/files/x.md.tmpl": {Data: []byte("x")}, "b/sections/X.md.tmpl": {Data: []byte("x")}}); err == nil {
		t.Error("two templates for one path: no error")
	}
}

func TestCheckPath(t *testing.T) {
	for _, name := range []string{"a", ".gitignore", ".github/x.md", ".claude/skills/a b.md"} {
		if err := checkPath(name); err != nil {
			t.Error(err)
		}
	}
	for _, name := range []string{"", ".", "..", "../a", "a/../b", "/a", "a//b", `a\b`, "C:/a", "a:b", ".git/config", "x/.GIT/y", "GIT~1/x", ".git./x", "a /b", "a\nb"} {
		if checkPath(name) == nil {
			t.Errorf("%q is allowed", name)
		}
	}
}
