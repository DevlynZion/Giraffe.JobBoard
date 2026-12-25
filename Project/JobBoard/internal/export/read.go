package export

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

type source struct {
	root     *os.Root
	manifest Manifest
	files    map[string]ManifestFile
	tables   map[string]store.PortableTable
}

func openSource(ctx context.Context, dir string) (*source, error) {
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("export: %q: %w", dir, err)
	}
	if info, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, refused("the folder %s does not exist; name the folder of an export", path)
	} else if err != nil {
		return nil, fmt.Errorf("export: %w", err)
	} else if !info.IsDir() {
		return nil, refused("%s is not a folder; name the folder of an export", path)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, fmt.Errorf("export: %w", err)
	}
	s := &source{root: root, files: map[string]ManifestFile{}, tables: tables()}
	if err := s.check(ctx); err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return s, nil
}

func (s *source) check(ctx context.Context) error {
	if err := s.readManifest(); err != nil {
		return err
	}
	for _, g := range groups {
		if err := s.verify(ctx, g); err != nil {
			return err
		}
	}
	return nil
}

func (s *source) readManifest() error {
	file, _, err := s.open(ManifestFileName)
	if errors.Is(err, fs.ErrNotExist) {
		return refused("not a complete export: %s is missing", ManifestFileName)
	}
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(file, maxManifestBytes+1))
	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("export: read %s: %w", ManifestFileName, err)
	}
	if len(data) > maxManifestBytes {
		return refused("%s is too large", ManifestFileName)
	}
	var header struct {
		Format        string `json:"format"`
		FormatVersion int    `json:"format_version"`
	}
	if err := json.Unmarshal(data, &header); err != nil || header.Format != FormatName {
		return refused("%s is not the manifest of a JobBoard export", ManifestFileName)
	}
	if header.FormatVersion > FormatVersion {
		return refused("the export has format version %d, but this jobboard knows only up to %d: upgrade jobboard", header.FormatVersion, FormatVersion)
	}
	if header.FormatVersion < 1 {
		return refused("the export has format version %d, which does not exist", header.FormatVersion)
	}
	if err := decodeStrict(data, &s.manifest); err != nil {
		return refused("%s is damaged", ManifestFileName)
	}
	return s.checkManifest()
}

func (s *source) checkManifest() error {
	m := s.manifest
	if m.Scope != ScopeInstance && m.Scope != ScopeBoard || m.Scope == ScopeBoard && len(m.Boards) != 1 {
		return refused("%s does not say what the export holds", ManifestFileName)
	}
	if m.Instance.ClockITime < 0 || m.Instance.ClockITime > maxNumber {
		return refused("%s has an impossible instance time", ManifestFileName)
	}
	for _, text := range []string{m.AppVersion, m.Instance.UID, m.Instance.Name} {
		if utf8.RuneCountInString(text) > maxTextRunes || strings.ContainsFunc(text, unicode.IsControl) {
			return refused("%s describes the instance in too long or unprintable text", ManifestFileName)
		}
	}
	kept := 0
	for name, t := range s.tables {
		if !t.KeepsIDs {
			continue
		}
		kept++
		if id, ok := m.LastIDs[name]; !ok || id < 0 || id > maxID {
			return refused("%s has no valid last ID of %s", ManifestFileName, name)
		}
	}
	if len(m.LastIDs) != kept {
		return refused("%s has the last ID of a table that needs none", ManifestFileName)
	}
	if len(m.Files) != len(groups) {
		return refused("%s must list %d files, not %d", ManifestFileName, len(groups), len(m.Files))
	}
	for i, g := range groups {
		f := m.Files[i]
		if f.Name != g.name {
			return refused("%s must list %s as file %d", ManifestFileName, g.name, i+1)
		}
		if f.Bytes < 0 || len(f.Rows) != len(g.tables) {
			return refused("%s has a wrong entry for %s", ManifestFileName, g.name)
		}
		for _, table := range g.tables {
			if n, ok := f.Rows[table]; !ok || n < 0 {
				return refused("%s has a wrong entry for %s", ManifestFileName, g.name)
			}
		}
		s.files[g.name] = f
	}
	return nil
}

func (s *source) open(name string) (*os.File, fs.FileInfo, error) {
	info, err := s.root.Lstat(name)
	if err != nil {
		return nil, nil, fmt.Errorf("export: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, refused("%s is not a regular file", name)
	}
	file, err := s.root.Open(name)
	if err != nil {
		return nil, nil, fmt.Errorf("export: %w", err)
	}
	return file, info, nil
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func damaged(name string) error {
	return refused("%s does not match its checksum in %s: the export is incomplete or was changed", name, ManifestFileName)
}

func (s *source) checked(name string, read func(r io.Reader) error) (err error) {
	file, info, err := s.open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return refused("not a complete export: %s is missing", name)
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	want := s.files[name]
	if info.Size() != want.Bytes {
		return damaged(name)
	}
	sum := sha256.New()
	if err := read(io.TeeReader(io.LimitReader(file, want.Bytes+1), sum)); err != nil {
		return err
	}
	return s.checkSum(name, sum)
}

func (s *source) checkSum(name string, sum hash.Hash) error {
	if hex.EncodeToString(sum.Sum(nil)) != s.files[name].SHA256 {
		return damaged(name)
	}
	return nil
}

func (s *source) verify(ctx context.Context, g fileGroup) error {
	return s.checked(g.name, func(r io.Reader) error {
		if _, err := io.Copy(io.Discard, contextReader{ctx, r}); err != nil {
			return fmt.Errorf("export: read %s: %w", g.name, err)
		}
		return nil
	})
}

func (s *source) eachRow(ctx context.Context, g fileGroup, fn func(t store.PortableTable, row store.Row) error) error {
	return s.checked(g.name, func(r io.Reader) error {
		scanner := bufio.NewScanner(contextReader{ctx, r})
		scanner.Buffer(make([]byte, 64<<10), maxLineBytes)
		at, number := 0, 0
		counted := map[string]int64{}
		for scanner.Scan() {
			number++
			var l line
			if err := decodeStrict(bytes.TrimSpace(scanner.Bytes()), &l); err != nil {
				return refused("%s line %d is not a row", g.name, number)
			}
			i := slices.Index(g.tables, l.Table)
			if i < at {
				return refused("%s line %d has a row of a table that does not belong there", g.name, number)
			}
			at = i
			t := s.tables[l.Table]
			row, err := decodeRow(t, l.Row)
			if err == nil {
				err = fn(t, row)
			}
			if err != nil {
				return atLine(g.name, number, l.Table, err)
			}
			counted[l.Table]++
		}
		if errors.Is(scanner.Err(), bufio.ErrTooLong) {
			return refused("%s line %d is too long", g.name, number+1)
		}
		if err := scanner.Err(); err != nil {
			return fmt.Errorf("export: read %s: %w", g.name, err)
		}
		for _, table := range g.tables {
			if counted[table] != s.files[g.name].Rows[table] {
				return refused("%s has %d rows of %s, but %s says %d", g.name, counted[table], table, ManifestFileName, s.files[g.name].Rows[table])
			}
		}
		return nil
	})
}

func atLine(name string, number int, table string, err error) error {
	if errors.Is(err, store.ErrRowRefused) {
		return refused("%s line %d (%s): %s", name, number, table, err)
	}
	return fmt.Errorf("%s line %d (%s): %w", name, number, table, err)
}
