package release_test

import (
	"cmp"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

const (
	licenseFile    = "LICENSE"
	noticesFile    = "THIRD-PARTY-NOTICES.txt"
	updateVariable = "JOBBOARD_UPDATE_NOTICES"
	noticesIntro   = `Third-party notices

The jobboard program contains the third-party software listed below, each under
its own licence. This file is generated: Document/Releasing.md says how.
`
	standardLibrary = "Go standard library"
	listFormat      = `{{if .Standard}}` + standardLibrary + `|||{{else if .Module.Main}}main|||{{else}}{{.Module.Path}}|{{.Module.Version}}|{{.Module.Dir}}|{{end}}{{.Dir}}|{{join .GoFiles ","}},{{join .SFiles ","}},{{join .HFiles ","}}`
)

var (
	releaseTargets  = []string{"windows/amd64", "windows/arm64", "darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64"}
	licenceFileName = regexp.MustCompile(`(?i)^(licen[sc]e|copying|copyright|notice|patents|unlicense)([-._].*)?$`)
	vendoredRow     = regexp.MustCompile("(?m)^\\| `assets/[^|]+\\| ([^| ]+) \\| ([^| ]+) \\|[^|]+\\| \\[[^]]+\\]\\(([^)]+)\\)")
	noticeHeading   = regexp.MustCompile(`(?m)^={80}\n(\S.*) (\S+)\n={80}$`)
	licenceGrant    = regexp.MustCompile(`(?i)permission\s+is\s+hereby\s+granted|permission\s+to\s+use,\s+copy|redistribution\s+and\s+use\s+in|provided\s+that\s+this\s+notice`)
	anyGrant        = regexp.MustCompile(licenceGrant.String() + "|" + apacheGrant.String())
	apacheGrant     = regexp.MustCompile(`(?i)licensed\s+under\s+the\s+apache\s+license`)
	copyrightLine   = regexp.MustCompile(`(?i)copyright|\(c\) \d{4}`)
)

type component struct {
	name, version string
	texts         []noticeText
}

type noticeText struct {
	file, body string
}

func TestThirdPartyNoticesMatchTheProgram(t *testing.T) {
	t.Parallel()
	components := builtComponents(t)
	want := renderNotices(components)
	path := filepath.Join(repositoryRoot(t), noticesFile)
	if os.Getenv(updateVariable) != "" {
		writeFile(t, path, want)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := normalised(string(data))
	for _, problem := range compareComponents(components, got) {
		t.Error(problem)
	}
	if !t.Failed() && got != want {
		t.Errorf("a licence text in %s is not the one of the dependency", noticesFile)
	}
	if t.Failed() {
		t.Logf("to regenerate %s, run: %s=1 go test ./release -run TestThirdPartyNotices -count=1", noticesFile, updateVariable)
	}
}

func TestThirdPartyNoticesReportAMissingOrOtherVersion(t *testing.T) {
	t.Parallel()
	text := []noticeText{{"LICENSE", "text"}}
	built := []component{{"example.com/a", "v1.0.0", text}, {"example.com/b", "v2.0.0", text}}
	for name, tc := range map[string]struct {
		listed []component
		want   []string
	}{
		"same":          {built, nil},
		"missing":       {built[:1], []string{"example.com/b v2.0.0 is missing"}},
		"other version": {[]component{built[0], {"example.com/b", "v1.9.0", text}}, []string{"example.com/b v2.0.0 is listed as v1.9.0"}},
		"not built":     {append(slices.Clone(built), component{"example.com/c", "v3.0.0", text}), []string{"example.com/c is not in the program"}},
	} {
		if got := compareComponents(built, renderNotices(tc.listed)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestLicenseIsMIT(t *testing.T) {
	t.Parallel()
	license := normalised(readFile(t, filepath.Join(repositoryRoot(t), licenseFile)))
	if !strings.HasPrefix(license, "MIT License\n\nCopyright (c) 2026 DevlynTheDev\n\nPermission is hereby granted, free of charge,") {
		t.Errorf("%s starts with %.120q", licenseFile, license)
	}
}

func TestNoticesInSourceFiles(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		source string
		apache bool
		want   []string
	}{
		"no licence":        {"// Copyright 2009 The Go Authors.\n// license that can be found in the LICENSE file.\n\npackage a\n", true, nil},
		"at the top":        {"// Copyright A\n//\n// Permission is hereby granted, free of charge\n\npackage a\n", false, []string{"Copyright A\n\nPermission is hereby granted, free of charge"}},
		"in the file":       {"package a\r\n\r\n// The C code came with this notice.\r\n// ====\r\n// Copyright B\r\n// is freely granted, provided that this notice\r\n// is preserved.\r\n// =====\r\n// Method\r\nfunc f() {}\r\n", false, []string{"Copyright B\nis freely granted, provided that this notice\nis preserved."}},
		"C comment":         {"/*\n * Copyright C\n * Redistribution and use in source and binary forms\n */\npackage a\n", false, []string{"Copyright C\nRedistribution and use in source and binary forms"}},
		"(C) and year":      {"// Notes\n// (C) 2010 E Inc.\n// Redistribution and use in source and binary forms\n// must retain the above copyright notice\n", false, []string{"(C) 2010 E Inc.\nRedistribution and use in source and binary forms\nmust retain the above copyright notice"}},
		"other holder line": {"// Written by F\n// =====\n// Redistribution and use in source and binary forms\n// must retain the above copyright notice\n", false, []string{"Written by F\n=====\nRedistribution and use in source and binary forms\nmust retain the above copyright notice"}},
		"Apache":            {"// Copyright D\n// Licensed under the Apache License, Version 2.0\n", true, []string{"Copyright D\nLicensed under the Apache License, Version 2.0"}},
		"wrapped":           {"// Copyright G\n// Permission is hereby\n// granted, free of charge\n", false, []string{"Copyright G\nPermission is hereby\ngranted, free of charge"}},
		"known":             {"// Copyright D\n// Licensed under the Apache License, Version 2.0\n", false, nil},
	} {
		if got := noticesIn(tc.source, tc.apache); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func compareComponents(built []component, notices string) []string {
	listed := map[string]string{}
	for _, heading := range noticeHeading.FindAllStringSubmatch(notices, -1) {
		listed[heading[1]] = heading[2]
	}
	var problems []string
	for _, c := range built {
		switch version, found := listed[c.name]; {
		case !found:
			problems = append(problems, fmt.Sprintf("%s %s is missing", c.name, c.version))
		case version != c.version:
			problems = append(problems, fmt.Sprintf("%s %s is listed as %s", c.name, c.version, version))
		}
		delete(listed, c.name)
	}
	for _, name := range slices.Sorted(maps.Keys(listed)) {
		problems = append(problems, name+" is not in the program")
	}
	return problems
}

func renderNotices(components []component) string {
	var out strings.Builder
	out.WriteString(noticesIntro)
	for _, c := range components {
		rule := strings.Repeat("=", 80)
		fmt.Fprintf(&out, "\n%s\n%s %s\n%s\n", rule, c.name, c.version, rule)
		for _, text := range c.texts {
			fmt.Fprintf(&out, "\n--- %s ---\n\n%s\n", text.file, text.body)
		}
	}
	return out.String()
}

type builtModule struct {
	version, dir string
	folders      []string
	files        map[string]bool
}

func builtComponents(t *testing.T) []component {
	t.Helper()
	module := filepath.Join(repositoryRoot(t), "Project", "JobBoard")
	readFile(t, filepath.Join(module, "go.mod"))
	modules := builtModules(t, module)
	standard := modules[standardLibrary]
	if standard == nil {
		t.Fatal("go list names no package of the standard library")
	}
	standard.version = "go" + goOutput(t, module, "list", "-m", "-f", "{{.GoVersion}}")
	standard.dir = goOutput(t, module, "env", "GOROOT")
	standard.folders = nil

	names := slices.DeleteFunc(slices.Sorted(maps.Keys(modules)), func(name string) bool { return name == standardLibrary })
	var components []component
	for _, name := range append([]string{standardLibrary}, names...) {
		m := modules[name]
		texts := licenceTexts(t, m.dir, m.folders)
		if len(texts) == 0 {
			t.Errorf("%s %s has no licence file", name, m.version)
		}
		components = append(components, component{name, m.version, append(texts, sourceNotices(t, m, texts)...)})
	}
	return append(components, vendoredAssets(t, filepath.Join(module, "internal", "web"))...)
}

func builtModules(t *testing.T, module string) map[string]*builtModule {
	t.Helper()
	modules := map[string]*builtModule{}
	for line := range strings.Lines(listTargets(t, module)) {
		fields := strings.Split(strings.TrimSpace(line), "|")
		if len(fields) != 5 {
			t.Fatalf("go list gave the line %q", line)
		}
		name, folder := fields[0], fields[3]
		if name == "main" {
			trackFolder(t, folder)
			continue
		}
		if modules[name] == nil {
			modules[name] = &builtModule{version: fields[1], dir: fields[2], files: map[string]bool{}}
		}
		modules[name].folders = append(modules[name].folders, folder)
		for file := range strings.SplitSeq(fields[4], ",") {
			if file != "" {
				modules[name].files[filepath.ToSlash(filepath.Join(folder, file))] = true
			}
		}
	}
	return modules
}

func sourceNotices(t *testing.T, m *builtModule, texts []noticeText) []noticeText {
	t.Helper()
	var known strings.Builder
	for _, text := range texts {
		known.WriteString(words(text.body) + "\n")
	}
	needsApache := !strings.Contains(known.String(), "Apache License")
	seen := map[string]bool{}
	var notices []noticeText
	for _, path := range slices.Sorted(maps.Keys(m.files)) {
		name, err := filepath.Rel(m.dir, path)
		if err != nil {
			t.Fatal(err)
		}
		for _, body := range noticesIn(readFile(t, path), needsApache) {
			key := words(body)
			if seen[key] || strings.Contains(known.String(), key) {
				continue
			}
			seen[key] = true
			notices = append(notices, noticeText{filepath.ToSlash(name), body})
		}
	}
	return notices
}

func noticesIn(source string, apache bool) []string {
	var notices, block []string
	inBlock := false
	finish := func() {
		body := strings.Trim(strings.Join(block, "\n"), "\n")
		if licenceGrant.MatchString(body) || apache && apacheGrant.MatchString(body) {
			notices = append(notices, fromCopyright(body))
		}
		block = nil
	}
	for line := range strings.Lines(normalised(source)) {
		text := strings.TrimSpace(line)
		switch {
		case inBlock:
			before, _, ends := strings.Cut(text, "*/")
			block = append(block, strings.TrimSpace(strings.TrimPrefix(before, "*")))
			inBlock = !ends
		case strings.HasPrefix(text, "//"):
			block = append(block, strings.TrimSpace(strings.TrimPrefix(text, "//")))
		case strings.HasPrefix(text, "/*"):
			before, _, ends := strings.Cut(text[2:], "*/")
			block = append(block, strings.TrimSpace(before))
			inBlock = !ends
		default:
			finish()
		}
	}
	finish()
	return notices
}

func fromCopyright(body string) string {
	grant := anyGrant.FindStringIndex(body)
	if at := copyrightLine.FindStringIndex(body[:grant[0]]); at != nil {
		start := strings.LastIndex(body[:at[0]], "\n") + 1
		body, grant[1] = body[start:], grant[1]-start
	}
	terms, _, _ := strings.Cut(body[grant[1]:], "\n=====")
	return strings.Trim(body[:grant[1]]+terms, "\n")
}

func words(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func listTargets(t *testing.T, module string) string {
	t.Helper()
	outputs := make([]string, len(releaseTargets))
	var wait sync.WaitGroup
	for i, target := range releaseTargets {
		goos, goarch, _ := strings.Cut(target, "/")
		wait.Go(func() {
			out, err := goCommand(module, []string{"CGO_ENABLED=0", "GOOS=" + goos, "GOARCH=" + goarch}, "list", "-deps", "-f", listFormat, "./cmd/jobboard").Output()
			if err != nil {
				t.Errorf("go list for %s: %v", target, err)
			}
			outputs[i] = string(out)
		})
	}
	wait.Wait()
	if t.Failed() {
		t.FailNow()
	}
	return strings.Join(outputs, "")
}

func goCommand(dir string, env []string, args ...string) *exec.Cmd {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	return cmd
}

func goOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := goCommand(dir, nil, args...).Output()
	if err != nil {
		t.Fatalf("go %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func trackFolder(t *testing.T, dir string) {
	t.Helper()
	folder, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := folder.Close(); err != nil {
		t.Fatal(err)
	}
}

func licenceTexts(t *testing.T, root string, packages []string) []noticeText {
	t.Helper()
	folders := map[string]bool{root: true}
	for _, dir := range packages {
		for ; len(dir) > len(root); dir = filepath.Dir(dir) {
			folders[dir] = true
		}
	}
	var texts []noticeText
	for dir := range folders {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if !isLicenceFile(entry) {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			name, err := filepath.Rel(root, path)
			if err != nil {
				t.Fatal(err)
			}
			texts = append(texts, noticeText{filepath.ToSlash(name), licenceBody(t, path)})
		}
	}
	slices.SortFunc(texts, func(a, b noticeText) int {
		return cmp.Or(cmp.Compare(strings.Count(a.file, "/"), strings.Count(b.file, "/")), cmp.Compare(a.file, b.file))
	})
	return texts
}

func isLicenceFile(entry fs.DirEntry) bool {
	return !entry.IsDir() && licenceFileName.MatchString(entry.Name()) && filepath.Ext(entry.Name()) != ".go"
}

func vendoredAssets(t *testing.T, web string) []component {
	t.Helper()
	var components []component
	for _, row := range vendoredRow.FindAllStringSubmatch(readFile(t, filepath.Join(web, "VENDORED.md")), -1) {
		body := licenceBody(t, filepath.Join(web, filepath.FromSlash(row[3])))
		components = append(components, component{row[1], row[2], []noticeText{{"LICENSE", body}}})
	}
	scripts, err := filepath.Glob(filepath.Join(web, "assets", "*.min.js"))
	if err != nil || len(scripts) == 0 || len(components) != len(scripts) {
		t.Errorf("VENDORED.md describes %d of the %d embedded scripts (%v)", len(components), len(scripts), err)
	}
	return components
}

func licenceBody(t *testing.T, path string) string {
	t.Helper()
	return strings.Trim(normalised(readFile(t, path)), "\n")
}

func normalised(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}
