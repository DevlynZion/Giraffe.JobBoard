package rank

import (
	"errors"
	"fmt"
)

const (
	digits          = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	base            = len(digits)
	integerZero     = "a0"
	smallestInteger = "A00000000000000000000000000"
	RebalanceLength = 64
)

var (
	ErrInvalidKey        = errors.New("rank: invalid key")
	ErrOrder             = errors.New("rank: keys out of order")
	errKeySpaceExhausted = errors.New("rank: key space exhausted")
)

func First() string {
	return integerZero
}

func Between(a, b string) (string, error) {
	if a != "" {
		if err := Validate(a); err != nil {
			return "", err
		}
	}
	if b != "" {
		if err := Validate(b); err != nil {
			return "", err
		}
	}
	if a != "" && b != "" && a >= b {
		return "", fmt.Errorf("%w: %q is not before %q", ErrOrder, a, b)
	}

	if a == "" {
		if b == "" {
			return integerZero, nil
		}
		ib, _ := integerPart(b)
		fb := b[len(ib):]
		if ib == smallestInteger {
			return ib + midpoint("", fb), nil
		}
		if ib < b {
			return ib, nil
		}
		prev, ok := decrementInteger(ib)
		if !ok {
			return "", errKeySpaceExhausted
		}
		return prev, nil
	}

	ia, _ := integerPart(a)
	fa := a[len(ia):]
	if b == "" {
		next, ok := incrementInteger(ia)
		if !ok {
			return ia + midpoint(fa, ""), nil
		}
		return next, nil
	}

	ib, _ := integerPart(b)
	fb := b[len(ib):]
	if ia == ib {
		return ia + midpoint(fa, fb), nil
	}
	next, ok := incrementInteger(ia)
	if !ok {
		return "", errKeySpaceExhausted
	}
	if next < b {
		return next, nil
	}
	return ia + midpoint(fa, ""), nil
}

func Spread(n int) []string {
	if n <= 0 {
		return nil
	}
	keys := make([]string, n)
	key := integerZero
	for i := range keys {
		keys[i] = key
		key, _ = incrementInteger(key)
	}
	return keys
}

func Validate(key string) error {
	if key == "" {
		return fmt.Errorf("%w: empty", ErrInvalidKey)
	}
	for i := 0; i < len(key); i++ {
		if digitValue(key[i]) < 0 {
			return fmt.Errorf("%w: %q has a character outside 0-9, A-Z, a-z", ErrInvalidKey, key)
		}
	}
	if key == smallestInteger {
		return fmt.Errorf("%w: %q is reserved", ErrInvalidKey, key)
	}
	ik, err := integerPart(key)
	if err != nil {
		return err
	}
	if len(key) > len(ik) && key[len(key)-1] == '0' {
		return fmt.Errorf("%w: %q has a fraction ending in 0", ErrInvalidKey, key)
	}
	return nil
}

func digitValue(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'A' && c <= 'Z':
		return int(c-'A') + 10
	case c >= 'a' && c <= 'z':
		return int(c-'a') + 36
	}
	return -1
}

func integerLength(head byte) (int, bool) {
	switch {
	case head >= 'a' && head <= 'z':
		return int(head-'a') + 2, true
	case head >= 'A' && head <= 'Z':
		return int('Z'-head) + 2, true
	}
	return 0, false
}

func integerPart(key string) (string, error) {
	n, ok := integerLength(key[0])
	if !ok {
		return "", fmt.Errorf("%w: %q has an invalid head %q", ErrInvalidKey, key, key[0])
	}
	if n > len(key) {
		return "", fmt.Errorf("%w: %q is shorter than its integer part", ErrInvalidKey, key)
	}
	return key[:n], nil
}

func incrementInteger(x string) (string, bool) {
	head := x[0]
	digs := []byte(x[1:])
	carry := true
	for i := len(digs) - 1; carry && i >= 0; i-- {
		d := digitValue(digs[i]) + 1
		if d == base {
			digs[i] = '0'
		} else {
			digs[i] = digits[d]
			carry = false
		}
	}
	if !carry {
		return string(head) + string(digs), true
	}
	switch head {
	case 'Z':
		return integerZero, true
	case 'z':
		return "", false
	}
	head++
	if head > 'a' {
		digs = append(digs, '0')
	} else {
		digs = digs[:len(digs)-1]
	}
	return string(head) + string(digs), true
}

func decrementInteger(x string) (string, bool) {
	head := x[0]
	digs := []byte(x[1:])
	borrow := true
	for i := len(digs) - 1; borrow && i >= 0; i-- {
		d := digitValue(digs[i]) - 1
		if d == -1 {
			digs[i] = digits[base-1]
		} else {
			digs[i] = digits[d]
			borrow = false
		}
	}
	if !borrow {
		return string(head) + string(digs), true
	}
	switch head {
	case 'a':
		return "Z" + digits[base-1:], true
	case 'A':
		return "", false
	}
	head--
	if head < 'Z' {
		digs = append(digs, digits[base-1])
	} else {
		digs = digs[:len(digs)-1]
	}
	return string(head) + string(digs), true
}

func midpoint(a, b string) string {
	if b != "" {
		n := 0
		for n < len(b) && charAt(a, n) == b[n] {
			n++
		}
		if n > 0 {
			rest := ""
			if n < len(a) {
				rest = a[n:]
			}
			return b[:n] + midpoint(rest, b[n:])
		}
	}
	digitA := 0
	if a != "" {
		digitA = digitValue(a[0])
	}
	digitB := base
	if b != "" {
		digitB = digitValue(b[0])
	}
	if digitB-digitA > 1 {
		return string(digits[(digitA+digitB+1)/2])
	}
	if len(b) > 1 {
		return b[:1]
	}
	rest := ""
	if len(a) > 1 {
		rest = a[1:]
	}
	return string(digits[digitA]) + midpoint(rest, "")
}

func charAt(s string, i int) byte {
	if i < len(s) {
		return s[i]
	}
	return '0'
}
