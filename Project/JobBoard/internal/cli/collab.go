package cli

import (
	"slices"
	"strconv"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/secretscan"
)

func itemID(kind, given string) (int64, error) {
	id, err := strconv.ParseInt(given, 10, 64)
	if err != nil || id < 1 {
		return 0, invalidInput(kind, "a "+kind+" ID is a positive whole number, not "+strconv.Quote(given))
	}
	return id, nil
}

func (a *app) warnOfSecret(field, text string) {
	a.warnOfSecretIn("ticket", field, text)
}

func (a *app) warnOfSecretIn(place, field, text string) {
	var kinds []string
	for _, found := range secretscan.Scan(text) {
		if kind := string(found.Kind); !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	if len(kinds) > 0 {
		a.out.Warning("the " + field + " looks like it contains a credential (" + strings.Join(kinds, ", ") +
			"); if it is real, revoke it and take it out of the " + place)
	}
}
