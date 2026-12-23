package repoinit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/secretscan"
)

const ConfigPath = ".jobboard/config.json"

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
	if err := json.Unmarshal(state.content, &config); err != nil {
		return Config{}, true, fmt.Errorf("repoinit: %s is not valid: %w", ConfigPath, err)
	}
	return config, true, nil
}

func parseRecord(state fileState) record {
	var r record
	if !state.exists || json.Unmarshal(state.content, &r) != nil {
		return record{}
	}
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
