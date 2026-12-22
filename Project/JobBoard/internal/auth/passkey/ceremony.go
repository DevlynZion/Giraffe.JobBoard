package passkey

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
)

const (
	CeremonyLifetime = 5 * time.Minute
	MaxCeremonies    = 10000
	ceremonyIDBytes  = 16
)

type ceremonyKind int

const (
	kindRegister ceremonyKind = iota + 1
	kindLogin
	kindReauth
	kindBootstrap
	kindJoin
	kindRecovery
)

type ceremony struct {
	kind      ceremonyKind
	accountID int64
	sessionID int64
	data      webauthn.SessionData
	join      *joining
	expires   time.Time
}

type ceremonies struct {
	mu      sync.Mutex
	pending map[string]ceremony
}

func newCeremonies() *ceremonies {
	return &ceremonies{pending: map[string]ceremony{}}
}

func (c *ceremonies) put(now time.Time, cer ceremony) (string, bool) {
	raw := make([]byte, ceremonyIDBytes)
	_, _ = rand.Read(raw)
	id := base64.RawURLEncoding.EncodeToString(raw)
	cer.expires = now.Add(CeremonyLifetime)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pending) >= MaxCeremonies {
		c.prune(now)
		if len(c.pending) >= MaxCeremonies {
			return "", false
		}
	}
	c.pending[id] = cer
	return id, true
}

func (c *ceremonies) take(now time.Time, id string, kind ceremonyKind) (ceremony, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cer, ok := c.pending[id]
	if !ok {
		return ceremony{}, false
	}
	delete(c.pending, id)
	if cer.kind != kind || !now.Before(cer.expires) {
		return ceremony{}, false
	}
	return cer, true
}

func (c *ceremonies) prune(now time.Time) {
	for id, cer := range c.pending {
		if !now.Before(cer.expires) {
			delete(c.pending, id)
		}
	}
}

func (c *ceremonies) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending)
}
