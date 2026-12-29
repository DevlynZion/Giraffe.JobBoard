package session

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	CookieName       = "jb_session"
	CSRFHeader       = "X-CSRF-Token"
	CSRFField        = "csrf_token"
	RandomBytes      = 32
	ValueLength      = 43
	IdleTimeout      = 12 * time.Hour
	AbsoluteLifetime = 7 * 24 * time.Hour
	csrfMessage      = "csrf"
)

func NewValue() (plain string, hash []byte) {
	raw := make([]byte, RandomBytes)
	_, _ = rand.Read(raw)
	plain = base64.RawURLEncoding.EncodeToString(raw)
	return plain, Hash(plain)
}

func Hash(plain string) []byte {
	sum := sha256.Sum256([]byte(plain))
	return sum[:]
}

func WellFormed(plain string) bool {
	if len(plain) != ValueLength {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(plain)
	return err == nil && len(raw) == RandomBytes
}

func CSRFToken(cookieValue string) string {
	mac := hmac.New(sha256.New, []byte(cookieValue))
	mac.Write([]byte(csrfMessage))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func ValidCSRF(cookieValue, presented string) bool {
	presented = strings.TrimSpace(presented)
	if cookieValue == "" || presented == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(CSRFToken(cookieValue)), []byte(presented)) == 1
}

func Cookie(value string, expires time.Time, secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     CookieName,
		Value:    value,
		Path:     "/",
		Expires:  expires.UTC(),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	}
}

func PreferenceCookie(name, value, path string, expires time.Time, secure bool) *http.Cookie {
	c := Cookie(value, expires, secure)
	c.Name, c.Path = name, path
	return c
}

func ExpiredCookie(secure bool) *http.Cookie {
	c := Cookie("", time.Unix(0, 0), secure)
	c.MaxAge = -1
	return c
}

func SecureFor(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return !loopbackHost(r.Host) || !loopbackHost(r.RemoteAddr)
}

func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func FromRequest(r *http.Request) (string, bool) {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	return c.Value, true
}
