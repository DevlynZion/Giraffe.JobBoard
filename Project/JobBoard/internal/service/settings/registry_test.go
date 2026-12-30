package settings

import (
	"strings"
	"testing"
)

func TestEverySettingHasItsOwnName(t *testing.T) {
	keys := map[string]string{}
	for _, def := range Registry() {
		if strings.TrimSpace(def.Name) == "" || def.Name == def.Key {
			t.Errorf("%s has no readable name", def.Key)
		}
		if other, taken := keys[def.Name]; taken {
			t.Errorf("%s and %s are both named %q", other, def.Key, def.Name)
		}
		keys[def.Name] = def.Key
	}
}
