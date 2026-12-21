package instance

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	BootstrapCodeFileName = "bootstrap-code"
	joinPath              = "/join?bootstrap=1"
)

func BootstrapCodePath(dataDir string) string {
	return filepath.Join(dataDir, SecretsDirName, BootstrapCodeFileName)
}

func JoinURL(port int) string {
	return "http://" + net.JoinHostPort(DefaultHost, strconv.Itoa(port)) + joinPath
}

func WriteBootstrapCode(dataDir, code string) error {
	dir := filepath.Join(dataDir, SecretsDirName)
	tmp, err := os.CreateTemp(dir, BootstrapCodeFileName+".*.tmp")
	if err != nil {
		return fmt.Errorf("instance: write %s: %w", BootstrapCodeFileName, err)
	}
	name := tmp.Name()
	_, werr := tmp.WriteString(code + "\n")
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr, ownerOnlyFile(name)); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("instance: write %s: %w", BootstrapCodeFileName, err)
	}
	if err := os.Rename(name, BootstrapCodePath(dataDir)); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("instance: write %s: %w", BootstrapCodeFileName, err)
	}
	return nil
}

func ReadBootstrapCode(dataDir string) (string, bool, error) {
	root, err := os.OpenRoot(filepath.Join(dataDir, SecretsDirName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("instance: read %s: %w", BootstrapCodeFileName, err)
	}
	body, err := root.ReadFile(BootstrapCodeFileName)
	err = errors.Join(err, root.Close())
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("instance: read %s: %w", BootstrapCodeFileName, err)
	}
	return strings.TrimSpace(string(body)), true, nil
}

func RemoveBootstrapCode(dataDir string) error {
	err := os.Remove(BootstrapCodePath(dataDir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("instance: remove %s: %w", BootstrapCodeFileName, err)
	}
	return nil
}
