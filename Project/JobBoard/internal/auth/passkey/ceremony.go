package passkey

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	CeremonyLifetime       = 5 * time.Minute
	MaxCeremonies          = 10000
	MaxCeremoniesPerSource = 20
	ceremonyIDBytes        = 16
	minSourceWait          = time.Second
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
	source    string
	accountID int64
	sessionID int64
	data      webauthn.SessionData
	join      *joining
	expires   time.Time
}

type ceremonies struct {
	mu      sync.Mutex
	limit   int
	pending map[string]ceremony
}

func newCeremonies() *ceremonies {
	return &ceremonies{limit: MaxCeremonies, pending: map[string]ceremony{}}
}

func (c *ceremonies) put(now time.Time, cer ceremony) (string, error) {
	raw := make([]byte, ceremonyIDBytes)
	_, _ = rand.Read(raw)
	id := base64.RawURLEncoding.EncodeToString(raw)
	cer.expires = now.Add(CeremonyLifetime)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	if err := c.checkSource(now, cer.source); err != nil {
		return "", err
	}
	if len(c.pending) >= c.limit {
		return "", errBusy
	}
	c.pending[id] = cer
	return id, nil
}

func (c *ceremonies) checkSource(now time.Time, source string) error {
	var held int
	var oldest time.Time
	for _, cer := range c.pending {
		if cer.source != source {
			continue
		}
		if held == 0 || cer.expires.Before(oldest) {
			oldest = cer.expires
		}
		held++
	}
	if held < MaxCeremoniesPerSource {
		return nil
	}
	return errs.With(errs.ErrRateLimited, errs.Details{
		RetryAfter: max(oldest.Sub(now), minSourceWait),
		Reason:     "too many passkey ceremonies in progress from this address",
	})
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
