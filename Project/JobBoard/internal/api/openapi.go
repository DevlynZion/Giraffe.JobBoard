package api

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

//go:embed openapi/*.yaml
var openapiFS embed.FS

const openapiBase = "base.yaml"

var embeddedOpenAPI = sync.OnceValues(func() (map[string]any, error) {
	return loadOpenAPI(openapiFragments())
})

func openapiFragments() fs.FS {
	sub, err := fs.Sub(openapiFS, "openapi")
	if err != nil {
		panic(err)
	}
	return sub
}

func loadOpenAPI(fsys fs.FS) (map[string]any, error) {
	names, err := fs.Glob(fsys, "*.yaml")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	doc, err := readFragment(fsys, openapiBase)
	if err != nil {
		return nil, err
	}
	if _, ok := doc["paths"]; !ok {
		doc["paths"] = map[string]any{}
	}
	for _, name := range names {
		if name == openapiBase {
			continue
		}
		frag, err := readFragment(fsys, name)
		if err != nil {
			return nil, err
		}
		if err := mergeFragment(doc, frag, name); err != nil {
			return nil, err
		}
	}
	return doc, nil
}

func readFragment(fsys fs.FS, name string) (map[string]any, error) {
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, fmt.Errorf("openapi fragment %s: %w", name, err)
	}
	var v any
	if err := yaml.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("openapi fragment %s: %w", name, err)
	}
	m, ok := normalizeYAML(v).(map[string]any)
	if !ok {
		return nil, fmt.Errorf("openapi fragment %s: top level must be a mapping", name)
	}
	return m, nil
}

func normalizeYAML(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			x[k] = normalizeYAML(val)
		}
		return x
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[fmt.Sprint(k)] = normalizeYAML(val)
		}
		return out
	case []any:
		for i, val := range x {
			x[i] = normalizeYAML(val)
		}
		return x
	}
	return v
}

func mergeFragment(doc, frag map[string]any, name string) error {
	for key, value := range frag {
		switch key {
		case "paths":
			if err := mergePaths(doc["paths"].(map[string]any), value, name); err != nil {
				return err
			}
		case "components":
			if err := mergeComponents(doc, value, name); err != nil {
				return err
			}
		default:
			return fmt.Errorf("openapi fragment %s: only paths and components may appear outside %s, found %q", name, openapiBase, key)
		}
	}
	return nil
}

func mergePaths(paths map[string]any, value any, name string) error {
	fragPaths, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("openapi fragment %s: paths must be a mapping", name)
	}
	for p, ops := range fragPaths {
		fragOps, ok := ops.(map[string]any)
		if !ok {
			return fmt.Errorf("openapi fragment %s: path %s must be a mapping", name, p)
		}
		existing, ok := paths[p].(map[string]any)
		if !ok {
			existing = map[string]any{}
			paths[p] = existing
		}
		for op, def := range fragOps {
			if _, dup := existing[op]; dup {
				return fmt.Errorf("openapi fragment %s: %s %s is already documented", name, op, p)
			}
			existing[op] = def
		}
	}
	return nil
}

func mergeComponents(doc map[string]any, value any, name string) error {
	fragComponents, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("openapi fragment %s: components must be a mapping", name)
	}
	components, ok := doc["components"].(map[string]any)
	if !ok {
		components = map[string]any{}
		doc["components"] = components
	}
	for section, entries := range fragComponents {
		fragEntries, ok := entries.(map[string]any)
		if !ok {
			return fmt.Errorf("openapi fragment %s: components.%s must be a mapping", name, section)
		}
		existing, ok := components[section].(map[string]any)
		if !ok {
			existing = map[string]any{}
			components[section] = existing
		}
		for entry, def := range fragEntries {
			if _, dup := existing[entry]; dup {
				return fmt.Errorf("openapi fragment %s: components.%s.%s is already defined", name, section, entry)
			}
			existing[entry] = def
		}
	}
	return nil
}

func openapiPath(pattern string) string {
	pattern = strings.TrimSuffix(pattern, "{$}")
	segments := strings.Split(pattern, "/")
	for i, s := range segments {
		if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "...}") {
			segments[i] = strings.TrimSuffix(s, "...}") + "}"
		}
	}
	return path.Clean(strings.Join(segments, "/"))
}

func undocumentedRoutes(routes []Route, doc map[string]any) []string {
	paths, _ := doc["paths"].(map[string]any)
	var missing []string
	for _, rt := range routes {
		if rt.Pattern != APIPrefix && !strings.HasPrefix(rt.Pattern, APIPrefix+"/") {
			continue
		}
		p := openapiPath(rt.Pattern)
		ops, _ := paths[p].(map[string]any)
		if _, ok := ops[strings.ToLower(rt.Method)]; !ok {
			missing = append(missing, rt.Method+" "+p)
		}
	}
	sort.Strings(missing)
	return missing
}

func openapiHandler(doc map[string]any) (http.HandlerFunc, error) {
	payload, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("openapi document: %w", err)
	}
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(payload)
	}, nil
}
