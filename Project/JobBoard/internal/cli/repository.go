package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

const (
	repositoryFolder = ".jobboard"
	repositoryConfig = "config.json"
)

type repository struct {
	Board       string `json:"board"`
	Instance    string `json:"instance"`
	InstanceUID string `json:"instance_uid"`
	Address     string `json:"address"`
}

func (r repository) name() string {
	if r.Instance == "" {
		return r.InstanceUID
	}
	return r.Instance
}

func (a *app) givenBoard() (string, error) {
	if !a.boardGiven() {
		return "", nil
	}
	return boardKey(a.flags.board)
}

func boardKey(given string) (string, error) {
	key := strings.ToUpper(strings.TrimSpace(given))
	if key == "" {
		return "", invalidInput(flagBoard, "the board key must not be empty")
	}
	return key, nil
}

func (a *app) chosenBoard() (string, error) {
	if board, err := a.givenBoard(); err != nil || board != "" {
		return board, err
	}
	repo, err := a.repository()
	if err != nil {
		return "", err
	}
	board := strings.ToUpper(strings.TrimSpace(repo.Board))
	if board == "" {
		return "", &client.Error{
			Code:    contract.InvalidInput,
			Message: "no board chosen: pass --board, or run the command in a repository linked to a board",
			Details: client.Details{Field: flagBoard},
		}
	}
	return board, nil
}

func (a *app) repository() (repository, error) {
	dir, err := a.workDir()
	if err != nil {
		return repository{}, err
	}
	root, ok := repositoryRoot(dir)
	if !ok {
		return repository{}, nil
	}
	path := filepath.Join(root, repositoryFolder, repositoryConfig)
	body, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return repository{}, nil
	}
	if err != nil {
		return repository{}, fmt.Errorf("read the repository configuration: %w", err)
	}
	var repo repository
	if err := json.Unmarshal(body, &repo); err != nil {
		return repository{}, &client.Error{
			Code:    contract.InvalidInput,
			Message: "the repository configuration " + path + " is not valid",
			Err:     err,
		}
	}
	return repo, nil
}

func repositoryRoot(dir string) (string, bool) {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}
