package repoinit

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

var (
	ErrNotRepository = errors.New("not the root of a git repository")
	ErrUnsafePath    = errors.New("the path is not a plain file inside the repository")
)

type repository struct {
	*os.Root
}

type fileState struct {
	exists  bool
	content []byte
	mode    fs.FileMode
}

func openRepository(dir string) (repository, error) {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		return repository{}, fmt.Errorf("repoinit: %s: %w", dir, ErrNotRepository)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return repository{}, fmt.Errorf("repoinit: open the repository: %w", err)
	}
	return repository{root}, nil
}

func checkPath(name string) error {
	unsafe := fmt.Errorf("%q: %w", name, ErrUnsafePath)
	if !fs.ValidPath(name) || name == "." || !filepath.IsLocal(filepath.FromSlash(name)) ||
		strings.ContainsAny(name, `\:`) || strings.ContainsFunc(name, unicode.IsControl) {
		return unsafe
	}
	for part := range strings.SplitSeq(strings.ToLower(name), "/") {
		if part == ".git" || strings.HasPrefix(part, "git~") || strings.TrimRight(part, ". ") != part {
			return unsafe
		}
	}
	return nil
}

func (r repository) read(name string) (fileState, error) {
	if err := checkPath(name); err != nil {
		return fileState{}, err
	}
	for i, char := range name {
		if char != '/' {
			continue
		}
		info, err := r.Lstat(name[:i])
		if errors.Is(err, fs.ErrNotExist) {
			return fileState{}, nil
		}
		if err != nil {
			return fileState{}, err
		}
		if !info.IsDir() {
			return fileState{}, fmt.Errorf("%s: %s is a link or not a folder: %w", name, name[:i], ErrUnsafePath)
		}
	}
	info, err := r.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{}, nil
	}
	if err != nil {
		return fileState{}, err
	}
	if !info.Mode().IsRegular() {
		return fileState{}, fmt.Errorf("%s is a link or not a file: %w", name, ErrUnsafePath)
	}
	content, err := r.ReadFile(name)
	if err != nil {
		return fileState{}, err
	}
	return fileState{exists: true, content: content, mode: info.Mode().Perm()}, nil
}

func (r repository) makeFolder(dir string) (created []string, err error) {
	if dir == "." {
		return nil, nil
	}
	created, err = r.makeFolder(path.Dir(dir))
	if err != nil {
		return created, err
	}
	err = r.Mkdir(dir, 0o755)
	if errors.Is(err, fs.ErrExist) {
		return created, nil
	}
	if err != nil {
		return created, err
	}
	return append(created, dir), nil
}

func (r repository) removeEmptyFolders(dir string) {
	for ; dir != "."; dir = path.Dir(dir) {
		if r.Remove(dir) != nil {
			return
		}
	}
}
