package credstore

import (
	"maps"
	"slices"
	"sync"
)

type Memory struct {
	mu      sync.Mutex
	secrets map[string]map[string]string
}

func NewMemory() *Memory {
	return &Memory{secrets: map[string]map[string]string{}}
}

func (m *Memory) Get(service, key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	secret, ok := m.secrets[service][key]
	if !ok {
		return "", ErrNotFound
	}
	return secret, nil
}

func (m *Memory) Set(service, key, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	setSecret(m.secrets, service, key, secret)
	return nil
}

func (m *Memory) Delete(service, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return deleteSecret(m.secrets, service, key)
}

func (m *Memory) Keys(service string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Sorted(maps.Keys(m.secrets[service])), nil
}

func setSecret(secrets map[string]map[string]string, service, key, secret string) {
	if secrets[service] == nil {
		secrets[service] = map[string]string{}
	}
	secrets[service][key] = secret
}

func deleteSecret(secrets map[string]map[string]string, service, key string) error {
	if _, ok := secrets[service][key]; !ok {
		return ErrNotFound
	}
	delete(secrets[service], key)
	if len(secrets[service]) == 0 {
		delete(secrets, service)
	}
	return nil
}
