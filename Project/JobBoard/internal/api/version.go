package api

import (
	"strconv"
	"strings"
)

const (
	HeaderClientVersion            = "Jobboard-Client-Version"
	HeaderMinClientVersion         = "Jobboard-Min-Client-Version"
	HeaderRecommendedClientVersion = "Jobboard-Recommended-Client-Version"
	HeaderIdempotencyKey           = "Idempotency-Key"
)

const (
	MinClientVersion         = "0.1.0"
	RecommendedClientVersion = "0.1.0"
)

func parseVersion(s string) ([3]int, bool) {
	var v [3]int
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if s == "" || len(parts) > 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func compareVersions(a, b [3]int) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func clientTooOld(clientVersion string) bool {
	client, ok := parseVersion(clientVersion)
	if !ok {
		return false
	}
	minimum, _ := parseVersion(MinClientVersion)
	return compareVersions(client, minimum) < 0
}
