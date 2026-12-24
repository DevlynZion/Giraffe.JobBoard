package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/fsperm"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
)

const (
	InstancesFileName = "instances.json"

	instancesFormat   = 1
	instancesDirMode  = 0o700
	instancesLockWait = 5 * time.Second
	instancesLockPoll = 20 * time.Millisecond
)

var ErrInstanceNotConfirmed = errors.New("the user has not confirmed this instance address")

type Instance struct {
	Address string `json:"address"`
	UID     string `json:"instance_uid"`
	Name    string `json:"name"`
}

type instancesFile struct {
	Format    int        `json:"format"`
	Instances []Instance `json:"instances"`
}

type InstanceStore struct {
	dir      string
	lockWait time.Duration
}

func NewInstanceStore(dir string) *InstanceStore {
	return &InstanceStore{dir: dir, lockWait: instancesLockWait}
}

func OpenInstanceStore() (*InstanceStore, error) {
	dir, err := paths.ConfigDir()
	if err != nil {
		return nil, err
	}
	return NewInstanceStore(dir), nil
}

func (s *InstanceStore) Path() string {
	return filepath.Join(s.dir, InstancesFileName)
}

func (s *InstanceStore) List() (known []Instance, err error) {
	release, err := s.lock()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("client: lock %s: %w", InstancesFileName, err)
	}
	defer func() { err = errors.Join(err, release()) }()
	f, err := s.load()
	return f.Instances, err
}

func (s *InstanceStore) Find(address string) (Instance, error) {
	address, err := NormalizeAddress(address)
	if err != nil {
		return Instance{}, err
	}
	known, err := s.List()
	if err != nil {
		return Instance{}, err
	}
	if i := indexOf(known, address); i >= 0 {
		return known[i], nil
	}
	return Instance{}, &Error{Code: contract.IdentityNotResolved, Message: "identity not resolved: " + address, Err: ErrInstanceNotConfirmed}
}

func (s *InstanceStore) Connect(opts Options) (*Client, error) {
	known, err := s.Find(opts.Address)
	if err != nil {
		return nil, err
	}
	opts.Address = known.Address
	return New(opts)
}

func (s *InstanceStore) SaveConfirmed(instance Instance) error {
	address, err := NormalizeAddress(instance.Address)
	if err != nil {
		return err
	}
	instance.Address = address
	if strings.TrimSpace(instance.UID) == "" {
		return invalid("instance_uid", "must not be empty")
	}
	return s.update(func(known []Instance) []Instance {
		return slices.Insert(without(known, address), 0, instance)
	})
}

func (s *InstanceStore) Remove(address string) error {
	address, err := NormalizeAddress(address)
	if err != nil {
		return err
	}
	return s.update(func(known []Instance) []Instance {
		return without(known, address)
	})
}

func without(known []Instance, address string) []Instance {
	return slices.DeleteFunc(known, func(i Instance) bool { return i.Address == address })
}

func indexOf(known []Instance, address string) int {
	return slices.IndexFunc(known, func(i Instance) bool { return i.Address == address })
}

func (s *InstanceStore) load() (instancesFile, error) {
	f := instancesFile{Format: instancesFormat}
	body, err := os.ReadFile(filepath.Clean(s.Path()))
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return instancesFile{}, fmt.Errorf("client: read %s: %w", InstancesFileName, err)
	}
	if err := json.Unmarshal(body, &f); err != nil {
		return instancesFile{}, fmt.Errorf("client: parse %s: %w", s.Path(), err)
	}
	if f.Format > instancesFormat {
		return instancesFile{}, fmt.Errorf("client: %s has format %d, but this jobboard knows only up to %d", s.Path(), f.Format, instancesFormat)
	}
	return f, nil
}

func (s *InstanceStore) update(change func([]Instance) []Instance) (err error) {
	if err := os.MkdirAll(s.dir, instancesDirMode); err != nil {
		return fmt.Errorf("client: write %s: %w", InstancesFileName, err)
	}
	release, err := s.lock()
	if err != nil {
		return fmt.Errorf("client: lock %s: %w", InstancesFileName, err)
	}
	defer func() { err = errors.Join(err, release()) }()
	f, err := s.load()
	if err != nil {
		return err
	}
	f.Format = instancesFormat
	f.Instances = change(f.Instances)
	if err := s.save(f); err != nil {
		return fmt.Errorf("client: write %s: %w", InstancesFileName, err)
	}
	return nil
}

func (s *InstanceStore) lock() (func() error, error) {
	deadline := time.Now().Add(s.lockWait)
	for {
		release, err := filelock.TryLock(s.Path() + ".lock")
		if err == nil || !errors.Is(err, filelock.ErrLocked) || time.Now().After(deadline) {
			return release, err
		}
		time.Sleep(instancesLockPoll)
	}
}

func (s *InstanceStore) save(f instancesFile) error {
	body, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, InstancesFileName+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	_, writeErr := tmp.Write(append(body, '\n'))
	closeErr := tmp.Close()
	_, permErr := fsperm.OwnerOnlyFile(name)
	if err := errors.Join(writeErr, closeErr, permErr); err != nil {
		return err
	}
	return os.Rename(name, s.Path())
}

func NormalizeAddress(address string) (string, error) {
	const field = "address"
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil {
		return "", invalid(field, "must be an http or https address such as http://localhost:7744")
	}
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if (scheme != "http" && scheme != "https") || host == "" {
		return "", invalid(field, "must be an http or https address such as http://localhost:7744")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return "", invalid(field, "must hold only the scheme, host and port")
	}
	if strings.Contains(host, "%") {
		return "", invalid(field, "must not hold an IPv6 zone")
	}
	if scheme == "http" && !isLoopback(host) {
		return "", invalid(field, "must use https unless the instance is on this machine")
	}
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port), nil
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host, nil
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}
