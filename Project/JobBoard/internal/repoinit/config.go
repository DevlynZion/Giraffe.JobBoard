package repoinit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/secretscan"
)

const ConfigPath = ".jobboard/config.json"

var ErrConfig = errors.New(ConfigPath + " is not valid; repair it or delete it by hand")

var boardPattern = regexp.MustCompile(`^[A-Z]{2,6}$`)

type Config struct {
	Board              string   `json:"board"`
	Instance           string   `json:"instance"`
	InstanceUID        string   `json:"instance_uid"`
	Address            string   `json:"address"`
	Agents             []string `json:"agents"`
	IntegrationVersion string   `json:"integration_version"`
}

type record struct {
	Config
	Files    []string          `json:"files"`
	Sections map[string]string `json:"sections"`
}

func ReadConfig(dir string) (config Config, found bool, err error) {
	repo, err := openRepository(dir)
	if err != nil {
		return Config{}, false, err
	}
	defer func() { err = errors.Join(err, repo.Close()) }()
	state, err := repo.read(ConfigPath)
	if err != nil || !state.exists {
		return Config{}, false, err
	}
	r, err := parseRecord(state)
	if err != nil {
		return Config{}, true, fmt.Errorf("repoinit: %w", err)
	}
	return r.Config, true, nil
}

func InstalledFiles(dir string) (files []string, err error) {
	repo, err := openRepository(dir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, repo.Close()) }()
	state, err := repo.read(ConfigPath)
	if err != nil || !state.exists {
		return nil, err
	}
	r, err := parseRecord(state)
	if err != nil {
		return nil, fmt.Errorf("repoinit: %w", err)
	}
	files = slices.Concat([]string{ConfigPath}, r.Files, slices.Collect(maps.Keys(r.Sections)))
	files = slices.DeleteFunc(files, func(name string) bool { return checkPath(name) != nil })
	slices.Sort(files)
	return slices.Compact(files), nil
}

func parseRecord(state fileState) (record, error) {
	var r record
	if !state.exists {
		return r, nil
	}
	if err := json.Unmarshal(state.content, &r); err != nil {
		return record{}, fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return r, nil
}

func (r record) lists(name string) bool {
	same := func(other string) bool { return strings.EqualFold(other, name) }
	return slices.ContainsFunc(r.Files, same) || slices.ContainsFunc(slices.Collect(maps.Keys(r.Sections)), same)
}

func (r record) withDeclined(previous record, declined []string) record {
	r.Files, r.Sections = slices.Clone(r.Files), maps.Clone(r.Sections)
	for _, name := range declined {
		same := func(other string) bool { return strings.EqualFold(other, name) }
		for _, file := range previous.Files {
			if same(file) && !r.lists(file) {
				r.Files = append(r.Files, file)
			}
		}
		for file, hash := range previous.Sections {
			_, updated := r.Sections[file]
			if same(file) && (updated || !slices.ContainsFunc(slices.Collect(maps.Keys(r.Sections)), same)) {
				r.Sections[file] = hash
			}
		}
	}
	slices.Sort(r.Files)
	return r
}

func (c Config) normalized() (Config, error) {
	if !boardPattern.MatchString(c.Board) {
		return Config{}, errors.New("repoinit: the board key must be 2 to 6 capital letters")
	}
	if strings.TrimSpace(c.Instance) == "" || strings.TrimSpace(c.InstanceUID) == "" {
		return Config{}, errors.New("repoinit: the instance name and instance uid must not be empty")
	}
	if !versionPattern.MatchString(c.IntegrationVersion) {
		return Config{}, fmt.Errorf("repoinit: %q is not an integration version", c.IntegrationVersion)
	}
	address, err := client.NormalizeAddress(c.Address)
	if err != nil {
		return Config{}, fmt.Errorf("repoinit: suggested address: %w", err)
	}
	c.Address = address
	for _, value := range []string{c.Instance, c.InstanceUID, c.Address} {
		if len(secretscan.Scan(value)) > 0 {
			return Config{}, errors.New("repoinit: the repository configuration must not hold a secret")
		}
	}
	c.Agents = append([]string{}, c.Agents...)
	slices.Sort(c.Agents)
	c.Agents = slices.Compact(c.Agents)
	return c, nil
}

func (r record) body() (string, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(r); err != nil {
		return "", err
	}
	return out.String(), nil
}
