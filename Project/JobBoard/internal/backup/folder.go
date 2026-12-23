package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/fsperm"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	SumsFileName  = "SHA256SUMS"
	timestamp     = "20060102T150405.000Z"
	folderMode    = 0o700
	ownerFileMode = 0o600
)

var folderName = regexp.MustCompile(`^(\d{8}T\d{6}\.\d{3}Z)-(scheduled|pre_clearout|pre_upgrade|manual)$`)

type location struct {
	dataDir string
	root    string
}

var errMismatch = errors.New("the files do not match " + SumsFileName)

type folder struct {
	started time.Time
	path    string
	sums    []byte
}

type contents struct {
	size int64
	sums []byte
}

func (c contents) sha256() []byte {
	sum := sha256.Sum256(c.sums)
	return sum[:]
}

func (l location) free(at time.Time, kind Kind) (time.Time, string) {
	for at = at.UTC().Truncate(time.Millisecond); ; at = at.Add(time.Millisecond) {
		path := filepath.Join(l.root, at.Format(timestamp)+"-"+string(kind))
		if _, err := os.Lstat(path); err != nil {
			return at, path
		}
	}
}

func (l location) current(path string) (string, bool) {
	name := filepath.Base(path)
	return filepath.Join(l.root, name), folderName.MatchString(name)
}

func (l location) remove(path string) error {
	current, ok := l.current(path)
	if !ok {
		return nil
	}
	info, err := os.Lstat(current)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := os.Remove(filepath.Join(current, SumsFileName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return os.RemoveAll(current)
}

func (l location) incomplete(problem error) bool {
	if errors.Is(problem, errMismatch) {
		return true
	}
	if !errors.Is(problem, fs.ErrNotExist) {
		return false
	}
	_, err := os.Stat(l.root)
	return err == nil
}

func (l location) write(ctx context.Context, path string) (contents, error) {
	c, err := verify(path)
	if err == nil || !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errMismatch) {
		return c, err
	}
	if err := l.remove(path); err != nil {
		return contents{}, err
	}
	c, err = l.fill(ctx, path)
	if err != nil {
		return contents{}, errors.Join(err, l.remove(path))
	}
	return c, nil
}

func (l location) fill(ctx context.Context, path string) (contents, error) {
	if err := makeRoot(l.root); err != nil {
		return contents{}, fmt.Errorf("create the backups folder: %w", err)
	}
	if err := os.Mkdir(path, folderMode); err != nil {
		return contents{}, err
	}
	if _, err := fsperm.OwnerOnlyDir(path); err != nil {
		return contents{}, err
	}
	if err := store.CopyDatabases(ctx, l.dataDir, path); err != nil {
		return contents{}, err
	}
	c, err := read(path, os.O_RDWR)
	if err != nil {
		return contents{}, err
	}
	if err := writeSums(path, c.sums); err != nil {
		return contents{}, fmt.Errorf("write %s: %w", SumsFileName, err)
	}
	for _, name := range []string{store.TaskFileName, store.SecurityFileName, SumsFileName} {
		if _, err := fsperm.OwnerOnlyFile(filepath.Join(path, name)); err != nil {
			return contents{}, err
		}
	}
	return c, nil
}

func makeRoot(root string) error {
	_, err := os.Stat(root)
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(root, folderMode); err != nil {
		return err
	}
	_, err = fsperm.OwnerOnlyDir(root)
	return err
}

func read(path string, flag int) (c contents, err error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return contents{}, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	var sums strings.Builder
	for _, name := range []string{store.TaskFileName, store.SecurityFileName} {
		size, sum, err := hashFile(root, name, flag)
		if err != nil {
			return contents{}, err
		}
		c.size += size
		sums.WriteString(hex.EncodeToString(sum) + "  " + name + "\n")
	}
	c.sums = []byte(sums.String())
	return c, nil
}

func hashFile(root *os.Root, name string, flag int) (size int64, sum []byte, err error) {
	file, err := root.OpenFile(name, flag, 0)
	if err != nil {
		return 0, nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	hash := sha256.New()
	size, err = io.Copy(hash, file)
	if err == nil && flag == os.O_RDWR {
		err = file.Sync()
	}
	return size, hash.Sum(nil), err
}

func writeSums(path string, sums []byte) (err error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	file, err := root.OpenFile(SumsFileName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, ownerFileMode)
	if err != nil {
		return err
	}
	_, werr := file.Write(sums)
	return errors.Join(werr, file.Sync(), file.Close())
}

func readSums(path string) (sums []byte, err error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	return root.ReadFile(SumsFileName)
}

func verify(path string) (contents, error) {
	stored, err := readSums(path)
	if err != nil {
		return contents{}, err
	}
	c, err := read(path, os.O_RDONLY)
	if err != nil {
		return contents{}, err
	}
	if !bytes.Equal(stored, c.sums) {
		return contents{}, fmt.Errorf("%s: %w", path, errMismatch)
	}
	return c, nil
}

func (l location) preUpgrades(now time.Time) ([]folder, error) {
	entries, err := os.ReadDir(l.root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var folders []folder
	for _, entry := range entries {
		match := folderName.FindStringSubmatch(entry.Name())
		if match == nil || Kind(match[2]) != KindPreUpgrade {
			continue
		}
		at, err := time.Parse(timestamp, match[1])
		if err != nil {
			continue
		}
		path := filepath.Join(l.root, entry.Name())
		sums, err := readSums(path)
		if errors.Is(err, fs.ErrNotExist) && l.abandoned(at, now) {
			_ = l.remove(path)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			folders = append(folders, folder{started: at, path: path, sums: sums})
		}
	}
	return folders, nil
}

func (l location) abandoned(at, now time.Time) bool {
	return filepath.Dir(l.root) == filepath.Clean(l.dataDir) || now.Sub(at) >= day
}
