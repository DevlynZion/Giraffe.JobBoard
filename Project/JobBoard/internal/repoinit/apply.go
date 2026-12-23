package repoinit

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
)

var (
	ErrUnconfirmed = errors.New("changes to text that JobBoard did not write need confirmation")
	ErrChanged     = errors.New("the file changed after the plan was made")
)

type transaction struct {
	repo    repository
	staged  map[string]string
	folders []string
}

func (p Plan) Apply(confirmed ...string) error {
	return p.apply(confirmed, func(string) error { return nil })
}

func (p Plan) apply(confirmed []string, beforeCommit func(string) error) (err error) {
	var missing []string
	for _, op := range p.NeedsConfirmation() {
		if !slices.Contains(confirmed, op.Path) {
			missing = append(missing, op.Path)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("repoinit: %w: %s", ErrUnconfirmed, strings.Join(missing, ", "))
	}
	if p.Empty() {
		return nil
	}
	repo, err := openRepository(p.dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, repo.Close()) }()
	tx := &transaction{repo: repo, staged: map[string]string{}}
	defer tx.discard()
	for _, op := range p.Operations {
		if err := tx.expect(op.Path, op.before); err != nil {
			return fmt.Errorf("repoinit: nothing was changed: %w", err)
		}
	}
	for _, op := range p.Operations {
		if err := tx.stage(op.Path, op.after); err != nil {
			return fmt.Errorf("repoinit: nothing was changed: %s: %w", op.Path, err)
		}
	}
	for i, op := range p.Operations {
		err := beforeCommit(op.Path)
		if err == nil {
			err = tx.replace(op.Path, op.before, op.after)
		}
		if err != nil {
			err = fmt.Errorf("repoinit: %s: %w", op.Path, err)
			return errors.Join(err, tx.undo(p.Operations[:i]))
		}
	}
	tx.folders = nil
	for _, op := range p.Operations {
		if !op.after.exists {
			repo.removeEmptyFolders(path.Dir(op.Path))
		}
	}
	return nil
}

func (tx *transaction) expect(name string, want fileState) error {
	got, err := tx.repo.read(name)
	if err != nil {
		return err
	}
	if got.exists != want.exists || !bytes.Equal(got.content, want.content) {
		return fmt.Errorf("%s: %w", name, ErrChanged)
	}
	return nil
}

func (tx *transaction) stage(name string, state fileState) error {
	if !state.exists {
		return nil
	}
	dir := path.Dir(name)
	folders, err := tx.repo.makeFolder(dir)
	tx.folders = append(tx.folders, folders...)
	if err != nil {
		return err
	}
	temporary := path.Join(dir, ".jobboard-"+rand.Text()+".tmp")
	file, err := tx.repo.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, state.mode|0o200)
	if err != nil {
		return err
	}
	tx.staged[name] = temporary
	_, err = file.Write(state.content)
	return errors.Join(err, file.Sync(), file.Close())
}

func (tx *transaction) replace(name string, before, after fileState) error {
	if err := tx.expect(name, before); err != nil {
		return err
	}
	readOnly := before.exists && before.mode&0o200 == 0
	if readOnly {
		if err := tx.repo.Chmod(name, before.mode|0o200); err != nil {
			return err
		}
	}
	err := tx.put(name, before.exists, after)
	if err != nil && readOnly {
		err = errors.Join(err, tx.repo.Chmod(name, before.mode))
	}
	return err
}

func (tx *transaction) put(name string, replacing bool, after fileState) error {
	if !after.exists {
		return tx.repo.Remove(name)
	}
	temporary := tx.staged[name]
	if replacing {
		if err := tx.repo.Chmod(temporary, after.mode); err != nil {
			return err
		}
	}
	if err := tx.repo.Rename(temporary, name); err != nil {
		return err
	}
	delete(tx.staged, name)
	return nil
}

func (tx *transaction) undo(done []Operation) error {
	var failed error
	for _, op := range slices.Backward(done) {
		err := tx.stage(op.Path, op.before)
		if err == nil && op.before.exists {
			err = tx.repo.Chmod(tx.staged[op.Path], op.before.mode)
		}
		if err == nil {
			err = tx.replace(op.Path, op.after, op.before)
		}
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("repoinit: %s was changed and could not be put back: %w", op.Path, err))
		}
	}
	return failed
}

func (tx *transaction) discard() {
	for _, temporary := range tx.staged {
		_ = tx.repo.Remove(temporary)
	}
	for _, dir := range slices.Backward(tx.folders) {
		_ = tx.repo.Remove(dir)
	}
}
