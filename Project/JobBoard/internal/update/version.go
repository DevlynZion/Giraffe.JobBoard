package update

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
)

const number = `(0|[1-9][0-9]{0,8})`

var (
	versionPattern = regexp.MustCompile(`^v?` + number + `\.` + number + `\.` + number + `(-[0-9A-Za-z.-]+)?$`)
	betweenTags    = regexp.MustCompile(`-(\d+-g[0-9a-f]+|dirty)$`)
)

type Version struct {
	core       [3]int
	prerelease string
}

func ParseVersion(text string) (Version, bool) {
	parts := versionPattern.FindStringSubmatch(text)
	if parts == nil || betweenTags.MatchString(text) {
		return Version{}, false
	}
	v := Version{prerelease: parts[4]}
	for i := range v.core {
		v.core[i], _ = strconv.Atoi(parts[i+1])
	}
	return v, v.core != [3]int{}
}

func (v Version) String() string {
	core := make([]string, len(v.core))
	for i, n := range v.core {
		core[i] = strconv.Itoa(n)
	}
	return strings.Join(core, ".") + v.prerelease
}

func (v Version) OlderThan(release Version) bool {
	for i := range v.core {
		if order := cmp.Compare(v.core[i], release.core[i]); order != 0 {
			return order < 0
		}
	}
	return v.prerelease != "" && release.prerelease == ""
}
