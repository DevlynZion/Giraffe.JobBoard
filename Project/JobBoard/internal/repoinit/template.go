package repoinit

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	CommonProduct = "common"

	templateSuffix = ".tmpl"
	filesFolder    = "files"
	sectionsFolder = "sections"
)

type Kind int

const (
	KindFile Kind = iota
	KindSection
)

type Template struct {
	Product string
	Path    string
	Kind    Kind
	Content string
}

var productPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

//go:embed all:templates
var embedded embed.FS

func Templates() ([]Template, error) {
	root, err := fs.Sub(embedded, "templates")
	if err != nil {
		return nil, err
	}
	return LoadTemplates(root)
}

func LoadTemplates(root fs.FS) ([]Template, error) {
	var templates []Template
	err := fs.WalkDir(root, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		t, err := parseTemplateName(name)
		if err != nil {
			return err
		}
		content, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		if t.Content, err = render(name, string(content)); err != nil {
			return err
		}
		templates = append(templates, t)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("repoinit: load templates: %w", err)
	}
	if err := checkTemplates(templates); err != nil {
		return nil, err
	}
	return templates, nil
}

func parseTemplateName(name string) (Template, error) {
	parts := strings.SplitN(name, "/", 3)
	target, hasSuffix := strings.CutSuffix(name, templateSuffix)
	if len(parts) != 3 || !hasSuffix || (parts[1] != filesFolder && parts[1] != sectionsFolder) {
		return Template{}, fmt.Errorf("%s is not named <product>/%s|%s/<path>%s", name, filesFolder, sectionsFolder, templateSuffix)
	}
	t := Template{Product: parts[0], Path: strings.TrimPrefix(target, parts[0]+"/"+parts[1]+"/")}
	if parts[1] == sectionsFolder {
		t.Kind = KindSection
	}
	return t, nil
}

func checkTemplates(templates []Template) error {
	seen := map[string]bool{strings.ToLower(ConfigPath): true}
	for _, t := range templates {
		if err := t.check(); err != nil {
			return fmt.Errorf("repoinit: template %s for %s: %w", t.Path, t.Product, err)
		}
		key := strings.ToLower(t.Path)
		if seen[key] {
			return fmt.Errorf("repoinit: template %s for %s: another template or the configuration has the same path", t.Path, t.Product)
		}
		seen[key] = true
	}
	return nil
}

func (t Template) check() error {
	if !productPattern.MatchString(t.Product) {
		return errors.New("the product name is not valid")
	}
	if err := checkPath(t.Path); err != nil {
		return err
	}
	if strings.TrimSpace(t.Content) == "" || !utf8.ValidString(t.Content) {
		return errors.New("the content must be UTF-8 text and not empty")
	}
	if t.Kind == KindFile {
		_, err := seal(t.Path, t.body(), "0")
		return err
	}
	style, err := commentStyleOf(t.Path)
	if err != nil {
		return err
	}
	if style.json {
		return errors.New("a JSON file cannot hold a managed section")
	}
	for line := range strings.Lines(t.Content) {
		if style.marker.MatchString(strings.TrimRight(line, "\r\n")) {
			return errors.New("the content holds a section marker")
		}
	}
	return nil
}

func (t Template) body() string {
	body := toLF(t.Content)
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	return body
}

func hasProduct(templates []Template, product string) bool {
	return slices.ContainsFunc(templates, func(t Template) bool { return t.Product == product })
}

func usesCRLF(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".cmd", ".bat", ".ps1", ".psm1":
		return true
	}
	return false
}

func toLF(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}

func toCRLF(text string) string {
	return strings.ReplaceAll(text, "\n", "\r\n")
}
