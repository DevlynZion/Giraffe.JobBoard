package update

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrSignature = errors.New("the signature of " + sumsName + " is not valid, so the release cannot be trusted")
	ErrChecksum  = errors.New("the checksum does not match, so the download is damaged or was changed")
)

func parseKey(text []byte) (*ecdsa.PublicKey, error) {
	block, _ := pem.Decode(text)
	if block == nil {
		return nil, errors.New("the release public key is not in PEM form")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("the release public key: %w", err)
	}
	key, ok := parsed.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("the release public key is not an ECDSA P-256 key")
	}
	return key, nil
}

func checkSignature(publicKey, sums, signature []byte) error {
	key, err := parseKey(publicKey)
	if err != nil {
		return err
	}
	der, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(signature)))
	if err != nil {
		return ErrSignature
	}
	digest := sha256.Sum256(sums)
	if !ecdsa.VerifyASN1(key, digest[:], der) {
		return ErrSignature
	}
	return nil
}

func checksumOf(sums []byte, name string) (sum [sha256.Size]byte, err error) {
	found := false
	for line := range strings.Lines(string(sums)) {
		text, file, _ := strings.Cut(strings.TrimRight(line, "\r\n"), "  ")
		if file != name {
			continue
		}
		raw, err := hex.DecodeString(text)
		if err != nil || len(raw) != len(sum) || found {
			return sum, fmt.Errorf("%s has no usable checksum for %s", sumsName, name)
		}
		copy(sum[:], raw)
		found = true
	}
	if !found {
		return sum, fmt.Errorf("%s does not name %s", sumsName, name)
	}
	return sum, nil
}

func checkSum(name string, body []byte, want [sha256.Size]byte) error {
	if sha256.Sum256(body) != want {
		return fmt.Errorf("%s: %w", name, ErrChecksum)
	}
	return nil
}
