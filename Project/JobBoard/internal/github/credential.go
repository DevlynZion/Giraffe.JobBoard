package github

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"
)

const (
	jwtHeader     = `{"alg":"RS256","typ":"JWT"}`
	jwtBackdate   = time.Minute
	jwtLifetime   = 9 * time.Minute
	pemPKCS1Block = "RSA PRIVATE KEY"
	pemPKCS8Block = "PRIVATE KEY"
)

var (
	ErrNotConfigured = errors.New("no GitHub App is set: run jobboard server github set-app on the instance host")
	ErrBadKey        = errors.New("not an RSA private key in PEM format, as GitHub makes for an App")
)

type Credential struct {
	AppID          int64
	InstallationID int64
	key            *rsa.PrivateKey
}

type Source func() (Credential, error)

func NewCredential(appID, installationID int64, keyPEM []byte) (Credential, error) {
	if appID <= 0 || installationID <= 0 {
		return Credential{}, errors.New("github: the App ID and the installation ID must be positive numbers")
	}
	key, err := parseKey(keyPEM)
	if err != nil {
		return Credential{}, err
	}
	return Credential{AppID: appID, InstallationID: installationID, key: key}, nil
}

func (c Credential) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, "GitHub App "+strconv.FormatInt(c.AppID, 10)+", installation "+strconv.FormatInt(c.InstallationID, 10))
}

func (c Credential) equal(other Credential) bool {
	return c.AppID == other.AppID && c.InstallationID == other.InstallationID && other.key != nil && c.key.Equal(other.key)
}

func (c Credential) jwt(now time.Time) (string, error) {
	claims, err := json.Marshal(map[string]any{
		"iat": now.Add(-jwtBackdate).Unix(),
		"exp": now.Add(jwtLifetime).Unix(),
		"iss": strconv.FormatInt(c.AppID, 10),
	})
	if err != nil {
		return "", fmt.Errorf("github: encode the App token: %w", err)
	}
	unsigned := base64.RawURLEncoding.EncodeToString([]byte(jwtHeader)) + "." + base64.RawURLEncoding.EncodeToString(claims)
	sum := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, c.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("github: sign the App token: %w", err)
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

func parseKey(keyPEM []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		return nil, ErrBadKey
	}
	switch block.Type {
	case pemPKCS1Block:
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, ErrBadKey
		}
		return key, nil
	case pemPKCS8Block:
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		key, ok := parsed.(*rsa.PrivateKey)
		if err != nil || !ok {
			return nil, ErrBadKey
		}
		return key, nil
	default:
		return nil, ErrBadKey
	}
}
