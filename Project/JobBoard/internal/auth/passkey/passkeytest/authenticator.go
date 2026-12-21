package passkeytest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
)

const (
	flagUserPresent    = 0x01
	flagUserVerified   = 0x04
	flagBackupEligible = 0x08
	flagBackupState    = 0x10
	flagAttestedData   = 0x40
	credentialIDBytes  = 32
)

type Credential struct {
	ID         []byte
	UserHandle []byte
	Counter    uint32
	key        *ecdsa.PrivateKey
}

type Authenticator struct {
	Origin         string
	SkipUserVerify bool
	BackupEligible bool
	FrozenCounter  bool

	mu          sync.Mutex
	credentials []*Credential
}

func New(origin string) *Authenticator {
	return &Authenticator{Origin: origin}
}

type creationOptions struct {
	PublicKey struct {
		Challenge string `json:"challenge"`
		RP        struct {
			ID string `json:"id"`
		} `json:"rp"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	} `json:"publicKey"`
}

type assertionOptions struct {
	PublicKey struct {
		Challenge        string `json:"challenge"`
		RPID             string `json:"rpId"`
		AllowCredentials []struct {
			ID string `json:"id"`
		} `json:"allowCredentials"`
	} `json:"publicKey"`
}

type clientData struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin bool   `json:"crossOrigin"`
}

type attestationObject struct {
	Fmt      string         `cbor:"fmt"`
	AttStmt  map[string]any `cbor:"attStmt"`
	AuthData []byte         `cbor:"authData"`
}

func (a *Authenticator) Register(options any) ([]byte, *Credential, error) {
	var opts creationOptions
	if err := remarshal(options, &opts); err != nil {
		return nil, nil, err
	}
	handle, err := b64(opts.PublicKey.User.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("user id: %w", err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	id := make([]byte, credentialIDBytes)
	_, _ = rand.Read(id)
	cred := &Credential{ID: id, UserHandle: handle, key: key}
	pub, err := key.PublicKey.Bytes()
	if err != nil {
		return nil, nil, err
	}
	cose, err := webauthncbor.Marshal(webauthncose.EC2PublicKeyData{
		PublicKeyData: webauthncose.PublicKeyData{KeyType: int64(webauthncose.EllipticKey), Algorithm: int64(webauthncose.AlgES256)},
		Curve:         int64(webauthncose.P256),
		XCoord:        pub[1:33],
		YCoord:        pub[33:65],
	})
	if err != nil {
		return nil, nil, err
	}
	var attested bytes.Buffer
	attested.Write(make([]byte, 16))
	_ = binary.Write(&attested, binary.BigEndian, uint16(credentialIDBytes))
	attested.Write(id)
	attested.Write(cose)
	authData := a.authData(opts.PublicKey.RP.ID, flagAttestedData, 0, attested.Bytes())
	attObj, err := webauthncbor.Marshal(attestationObject{Fmt: "none", AttStmt: map[string]any{}, AuthData: authData})
	if err != nil {
		return nil, nil, err
	}
	cdj, err := json.Marshal(clientData{Type: "webauthn.create", Challenge: opts.PublicKey.Challenge, Origin: a.Origin})
	if err != nil {
		return nil, nil, err
	}
	a.mu.Lock()
	a.credentials = append(a.credentials, cred)
	a.mu.Unlock()
	body, err := json.Marshal(map[string]any{
		"id":    enc(id),
		"rawId": enc(id),
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    enc(cdj),
			"attestationObject": enc(attObj),
			"transports":        []string{"internal"},
		},
		"clientExtensionResults": map[string]any{},
	})
	return body, cred, err
}

func (a *Authenticator) Assert(options any) ([]byte, error) {
	var opts assertionOptions
	if err := remarshal(options, &opts); err != nil {
		return nil, err
	}
	cred, err := a.pick(opts)
	if err != nil {
		return nil, err
	}
	return a.AssertWith(cred, opts.PublicKey.Challenge, opts.PublicKey.RPID)
}

func (a *Authenticator) AssertWith(cred *Credential, challenge, rpID string) ([]byte, error) {
	a.mu.Lock()
	if !a.FrozenCounter {
		cred.Counter++
	}
	counter := cred.Counter
	a.mu.Unlock()
	authData := a.authData(rpID, 0, counter, nil)
	cdj, err := json.Marshal(clientData{Type: "webauthn.get", Challenge: challenge, Origin: a.Origin})
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(cdj)
	digest := sha256.Sum256(append(append([]byte{}, authData...), hash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, cred.key, digest[:])
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"id":    enc(cred.ID),
		"rawId": enc(cred.ID),
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    enc(cdj),
			"authenticatorData": enc(authData),
			"signature":         enc(sig),
			"userHandle":        enc(cred.UserHandle),
		},
		"clientExtensionResults": map[string]any{},
	})
}

func Challenge(options any) (string, error) {
	var opts assertionOptions
	if err := remarshal(options, &opts); err != nil {
		return "", err
	}
	return opts.PublicKey.Challenge, nil
}

func (a *Authenticator) pick(opts assertionOptions) (*Credential, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(opts.PublicKey.AllowCredentials) == 0 {
		if len(a.credentials) == 0 {
			return nil, errors.New("passkeytest: no credential")
		}
		return a.credentials[len(a.credentials)-1], nil
	}
	for _, allowed := range opts.PublicKey.AllowCredentials {
		id, err := b64(allowed.ID)
		if err != nil {
			return nil, err
		}
		for _, c := range a.credentials {
			if bytes.Equal(c.ID, id) {
				return c, nil
			}
		}
	}
	return nil, errors.New("passkeytest: no allowed credential")
}

func (a *Authenticator) authData(rpID string, extra byte, counter uint32, attested []byte) []byte {
	rpHash := sha256.Sum256([]byte(rpID))
	flags := byte(flagUserPresent) | extra
	if !a.SkipUserVerify {
		flags |= flagUserVerified
	}
	if a.BackupEligible {
		flags |= flagBackupEligible | flagBackupState
	}
	out := append([]byte{}, rpHash[:]...)
	out = append(out, flags)
	out = binary.BigEndian.AppendUint32(out, counter)
	return append(out, attested...)
}

func remarshal(in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func enc(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func b64(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(s)
}
