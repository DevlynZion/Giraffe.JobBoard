package token

import (
	"crypto/rand"
	"crypto/sha256"
	"math/big"
	"strings"
)

const (
	Prefix      = "jbt_"
	RandomBytes = 32
	BodyLength  = 43
	Length      = len(Prefix) + BodyLength
	HintLength  = 4
)

const base62Digits = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

func New() (plain string, hash []byte, hint string) {
	raw := make([]byte, RandomBytes)
	_, _ = rand.Read(raw)
	plain = Prefix + encodeBase62(raw)
	return plain, Hash(plain), Hint(plain)
}

func Hash(plain string) []byte {
	sum := sha256.Sum256([]byte(plain))
	return sum[:]
}

func Hint(plain string) string {
	if len(plain) < HintLength {
		return plain
	}
	return plain[len(plain)-HintLength:]
}

func WellFormed(plain string) bool {
	if len(plain) != Length || !strings.HasPrefix(plain, Prefix) {
		return false
	}
	for _, c := range []byte(plain[len(Prefix):]) {
		if strings.IndexByte(base62Digits, c) < 0 {
			return false
		}
	}
	return true
}

func encodeBase62(raw []byte) string {
	text := new(big.Int).SetBytes(raw).Text(62)
	if len(text) < BodyLength {
		text = strings.Repeat("0", BodyLength-len(text)) + text
	}
	return text
}
