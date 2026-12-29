package credstore

import (
	"errors"

	"github.com/zalando/go-keyring"
)

type Keyring struct{}

func (Keyring) Get(service, key string) (string, error) {
	secret, err := keyring.Get(service, key)
	return secret, mapKeyringError(err)
}

func (Keyring) Set(service, key, secret string) error {
	return mapKeyringError(keyring.Set(service, key, secret))
}

func (Keyring) Delete(service, key string) error {
	return mapKeyringError(keyring.Delete(service, key))
}

func (Keyring) Keys(service string) ([]string, error) {
	return keyring.ListUsers(service)
}

func mapKeyringError(err error) error {
	if errors.Is(err, keyring.ErrNotFound) {
		return ErrNotFound
	}
	return err
}
