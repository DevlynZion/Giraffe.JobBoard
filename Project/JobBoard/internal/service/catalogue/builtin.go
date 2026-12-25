package catalogue

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

//go:embed builtin.json
var builtinJSON []byte

type Signs struct {
	Env         []string `json:"env,omitempty"`
	EnvPrefixes []string `json:"env_prefixes,omitempty"`
	Processes   []string `json:"processes,omitempty"`
}

func (s Signs) Empty() bool {
	return len(s.Env) == 0 && len(s.EnvPrefixes) == 0 && len(s.Processes) == 0
}

func (s Signs) MatchEnv(env map[string]string) bool {
	for _, name := range s.Env {
		if env[name] != "" {
			return true
		}
	}
	for _, prefix := range s.EnvPrefixes {
		for name, value := range env {
			if value != "" && strings.HasPrefix(name, prefix) {
				return true
			}
		}
	}
	return false
}

type BuiltinProduct struct {
	Key     string         `json:"key"`
	Name    string         `json:"name"`
	Detect  Signs          `json:"detect"`
	Retired bool           `json:"retired,omitempty"`
	Models  []BuiltinModel `json:"models"`
}

type BuiltinModel struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Retired bool   `json:"retired,omitempty"`
}

type builtinFile struct {
	Products []BuiltinProduct `json:"products"`
}

var loadBuiltin = sync.OnceValues(func() ([]BuiltinProduct, error) {
	return parseBuiltin(builtinJSON)
})

func Builtin() ([]BuiltinProduct, error) {
	return loadBuiltin()
}

func parseBuiltin(data []byte) ([]BuiltinProduct, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var file builtinFile
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("catalogue: built-in list: %w", err)
	}
	products := make(map[string]bool, len(file.Products))
	for _, p := range file.Products {
		if err := validKey(p.Key); err != nil {
			return nil, fmt.Errorf("catalogue: built-in product %q: %w", p.Key, err)
		}
		if err := validName(p.Name); err != nil {
			return nil, fmt.Errorf("catalogue: built-in product %q: %w", p.Key, err)
		}
		if products[p.Key] {
			return nil, fmt.Errorf("catalogue: built-in product %q listed twice", p.Key)
		}
		products[p.Key] = true
		models := make(map[string]bool, len(p.Models))
		for _, m := range p.Models {
			if err := validKey(m.Key); err != nil {
				return nil, fmt.Errorf("catalogue: built-in model %s/%q: %w", p.Key, m.Key, err)
			}
			if err := validName(m.Name); err != nil {
				return nil, fmt.Errorf("catalogue: built-in model %s/%q: %w", p.Key, m.Key, err)
			}
			if models[m.Key] {
				return nil, fmt.Errorf("catalogue: built-in model %s/%q listed twice", p.Key, m.Key)
			}
			models[m.Key] = true
		}
	}
	return file.Products, nil
}

func Detect(env map[string]string) string {
	products, err := Builtin()
	if err != nil {
		return ""
	}
	for _, p := range products {
		if !p.Retired && p.Detect.MatchEnv(env) {
			return p.Key
		}
	}
	return ""
}
