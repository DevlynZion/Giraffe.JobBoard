package repoinit

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

const otherProduct = "other"

var instructionFiles = []struct{ path, product string }{
	{"CLAUDE.md", ClaudeProduct},
	{"AGENTS.md", GenericProduct},
	{".github/copilot-instructions.md", GenericProduct},
	{"GEMINI.md", GenericProduct},
}

type InitRequest struct {
	Dir       string
	Templates []Template
	Version   string
	Board     string
	Products  []string
}

type InitPreview struct {
	Board      string
	Files      Plan
	Enrollment *client.EnrollmentLimits
}

type InitHost interface {
	ChooseInstance(ctx context.Context, setUp bool) (client.Instance, error)
	SignIn(ctx context.Context, instance client.Instance) error
	ChooseBoard(ctx context.Context) (string, error)
	ChooseProducts(ctx context.Context, found, suggested []string) ([]string, error)
	MissingEnrollment(ctx context.Context, board string) (*client.EnrollmentLimits, error)
	Confirm(ctx context.Context, preview InitPreview) error
	Write(plan Plan) (written Plan, left []string, err error)
	CreateEnrollment(ctx context.Context, board string, limits client.EnrollmentLimits) error
}

type InitResult struct {
	Config   Config
	SetUp    bool
	Files    Plan
	Left     []string
	Enrolled bool
}

func (r InitRequest) Run(ctx context.Context, host InitHost) (InitResult, error) {
	config, _, err := ReadConfig(r.Dir)
	if err != nil {
		return InitResult{}, err
	}
	result := InitResult{Config: config, SetUp: config.linked()}
	if result.SetUp {
		if err := r.agreesWith(config); err != nil {
			return InitResult{}, err
		}
	}
	instance, err := host.ChooseInstance(ctx, result.SetUp)
	if err != nil {
		return InitResult{}, err
	}
	if result.SetUp && instance.UID != config.InstanceUID {
		return InitResult{}, alreadyLinked("instance " + config.Instance)
	}
	if err := host.SignIn(ctx, instance); err != nil {
		return InitResult{}, err
	}
	if !result.SetUp {
		if result.Config, result.Files, err = r.plan(ctx, host, instance); err != nil {
			return InitResult{}, err
		}
	}
	board := result.Config.Board
	limits, err := host.MissingEnrollment(ctx, board)
	if err != nil {
		return InitResult{}, err
	}
	if result.Files.Empty() && limits == nil {
		return result, nil
	}
	if err := host.Confirm(ctx, InitPreview{Board: board, Files: result.Files, Enrollment: limits}); err != nil {
		return InitResult{}, err
	}
	if !result.Files.Empty() {
		if result.Files, result.Left, err = host.Write(result.Files); err != nil {
			return InitResult{}, err
		}
	}
	if limits != nil {
		if err := host.CreateEnrollment(ctx, board, *limits); err != nil {
			return InitResult{}, err
		}
		result.Enrolled = true
	}
	return result, nil
}

func (r InitRequest) plan(ctx context.Context, host InitHost, instance client.Instance) (Config, Plan, error) {
	board, err := host.ChooseBoard(ctx)
	if err != nil {
		return Config{}, Plan{}, err
	}
	products := r.Products
	if len(products) == 0 {
		found, suggested, err := detectProducts(r.Dir)
		if err != nil {
			return Config{}, Plan{}, err
		}
		if products, err = host.ChooseProducts(ctx, found, suggested); err != nil {
			return Config{}, Plan{}, err
		}
	}
	config := Config{
		Board: board, Instance: instance.Name, InstanceUID: instance.UID, Address: instance.Address,
		Agents: products, IntegrationVersion: r.Version,
	}
	files, err := PlanInstall(r.Dir, r.Templates, config)
	return config, files, err
}

func (r InitRequest) agreesWith(config Config) error {
	if r.Board != "" && r.Board != config.Board {
		return alreadyLinked("board " + config.Board)
	}
	if len(r.Products) > 0 && !slices.Equal(r.Products, slices.Sorted(slices.Values(config.Agents))) {
		return alreadyLinked("the agent products " + ProductList(config.Agents))
	}
	return nil
}

func (c Config) linked() bool {
	return c.InstanceUID != "" && boardPattern.MatchString(c.Board)
}

func alreadyLinked(what string) error {
	return &client.Error{Code: contract.Conflict, Message: "nothing changed: this repository is already set up with " + what +
		`; to set it up differently, run "jobboard repo remove" first`}
}

func detectProducts(dir string) (found, products []string, err error) {
	for _, file := range instructionFiles {
		_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(file.path)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("repoinit: %w", err)
		}
		found, products = append(found, file.path), append(products, file.product)
	}
	if len(products) == 0 {
		products = []string{ClaudeProduct}
	}
	slices.Sort(products)
	return found, slices.Compact(products), nil
}

func ParseProducts(text string) ([]string, error) {
	var products []string
	for name := range strings.SplitSeq(text, ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == otherProduct {
			name = GenericProduct
		}
		if !slices.ContainsFunc(Products(), func(p Product) bool { return p.Key == name }) {
			return nil, &client.Error{Code: contract.InvalidInput, Details: client.Details{Field: "products"}, Message: fmt.Sprintf(
				"the agent products must be %s, or both separated by a comma, not %q", strings.Join([]string{ClaudeProduct, otherProduct}, " or "), text)}
		}
		products = append(products, name)
	}
	slices.Sort(products)
	return slices.Compact(products), nil
}

func ProductList(keys []string) string {
	names := slices.Clone(keys)
	for i, key := range names {
		if key == GenericProduct {
			names[i] = otherProduct
		}
	}
	return strings.Join(names, ",")
}
