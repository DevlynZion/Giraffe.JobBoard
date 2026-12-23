package client

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

type Compatibility struct {
	Client      string
	Minimum     string
	Recommended string
}

func (c Compatibility) TooOld() bool {
	return older(c.Client, c.Minimum)
}

func (c Compatibility) UpgradeRecommended() bool {
	return older(c.Client, c.Recommended)
}

func (c Compatibility) Notice() string {
	switch {
	case c.TooOld():
		return fmt.Sprintf("jobboard %s is too old for this instance, which refuses its changes; upgrade to %s or later", c.Client, c.Minimum)
	case c.UpgradeRecommended():
		return fmt.Sprintf("jobboard %s is older than this instance recommends; upgrade to %s or later", c.Client, c.Recommended)
	default:
		return ""
	}
}

func (c *Client) Compatibility() Compatibility {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.compat
}

func (c *Client) noteVersions(h http.Header) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := parseVersion(h.Get(HeaderMinClientVersion)); ok {
		c.compat.Minimum = v.String()
	}
	if v, ok := parseVersion(h.Get(HeaderRecommendedClientVersion)); ok {
		c.compat.Recommended = v.String()
	}
}

func (c *Client) checkWritable() error {
	compat := c.Compatibility()
	if !compat.TooOld() {
		return nil
	}
	return &Error{
		Code:    contract.ClientTooOld,
		Message: "client too old: " + compat.Notice(),
		Details: Details{Reason: "upgrade the client to " + compat.Minimum + " or later"},
	}
}

type version [3]int

func (v version) String() string {
	return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2])
}

func parseVersion(s string) (version, bool) {
	var v version
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) > len(v) {
		return version{}, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return version{}, false
		}
		v[i] = n
	}
	return v, true
}

func older(client, wanted string) bool {
	have, ok := parseVersion(client)
	if !ok {
		return false
	}
	want, ok := parseVersion(wanted)
	if !ok {
		return false
	}
	for i := range have {
		if have[i] != want[i] {
			return have[i] < want[i]
		}
	}
	return false
}
