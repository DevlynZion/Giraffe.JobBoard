package update

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	newMark   = ".new-"
	asideMark = ".old-"
)

func Replace(program string, body []byte) (err error) {
	info, err := os.Stat(program)
	if err != nil {
		return err
	}
	next, err := os.CreateTemp(filepath.Dir(program), filepath.Base(program)+newMark+"*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(next.Name()) }()
	_, writeErr := next.Write(body)
	if err := errors.Join(writeErr, next.Sync(), next.Close(), os.Chmod(next.Name(), info.Mode().Perm())); err != nil {
		return err
	}
	if runtime.GOOS == windows {
		return swapAside(next.Name(), program)
	}
	return os.Rename(next.Name(), program)
}

func swapAside(next, program string) error {
	aside := asidePath(filepath.Dir(program), program)
	if err := os.Rename(program, aside); err != nil {
		return err
	}
	if err := os.Rename(next, program); err != nil {
		return errors.Join(err, os.Rename(aside, program))
	}
	_ = os.Remove(aside)
	return nil
}

func Remove(program string) (left string, err error) {
	err = os.Remove(program)
	if err == nil || errors.Is(err, fs.ErrNotExist) || runtime.GOOS != windows {
		return "", err
	}
	for _, dir := range []string{os.TempDir(), filepath.Dir(program)} {
		aside := asidePath(dir, program)
		if os.Rename(program, aside) == nil {
			return aside, nil
		}
	}
	return "", err
}

func CleanUp(program string) {
	dir, base := filepath.Dir(program), filepath.Base(program)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), base+asideMark) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

func asidePath(dir, program string) string {
	return filepath.Join(dir, filepath.Base(program)+asideMark+rand.Text()[:8])
}
