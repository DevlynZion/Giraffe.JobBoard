package web

import (
	"io/fs"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var colourProperty = regexp.MustCompile(`--([a-z-]+): #([0-9a-f]{6});`)

func luminance(t *testing.T, colour string) float64 {
	t.Helper()
	rgb, err := strconv.ParseUint(colour, 16, 32)
	if err != nil {
		t.Fatalf("colour %q: %v", colour, err)
	}
	out := 0.0
	for _, part := range []struct {
		shift  int
		weight float64
	}{{16, 0.2126}, {8, 0.7152}, {0, 0.0722}} {
		c := float64(rgb>>part.shift&0xff) / 255
		if c <= 0.04045 {
			c /= 12.92
		} else {
			c = math.Pow((c+0.055)/1.055, 2.4)
		}
		out += part.weight * c
	}
	return out
}

func TestColoursKeepTheirContrast(t *testing.T) {
	css, err := fs.ReadFile(assetFiles, "assets/app.css")
	if err != nil {
		t.Fatal(err)
	}
	light, dark, found := strings.Cut(string(css), "@media (prefers-color-scheme: dark)")
	if !found {
		t.Fatal("no dark colours")
	}
	const text, line = 4.5, 3
	for mode, source := range map[string]string{"light": light, "dark": dark} {
		colours := map[string]string{}
		for _, m := range colourProperty.FindAllStringSubmatch(source, -1) {
			colours[m[1]] = m[2]
		}
		for _, c := range []struct {
			limit float64
			front string
			backs []string
		}{
			{text, "text", []string{"background", "surface", "card", "button", "button-hover", "count"}},
			{text, "text-muted", []string{"background", "surface", "card"}},
			{text, "accent", []string{"background", "surface", "card"}},
			{text, "accent-text", []string{"accent"}},
			{text, "primary-text", []string{"primary", "primary-hover"}},
			{text, "warning-text", []string{"warning"}},
			{text, "danger-text", []string{"danger"}},
			{line, "field-border", []string{"background", "surface", "card"}},
		} {
			for _, back := range c.backs {
				a, b := luminance(t, colours[c.front]), luminance(t, colours[back])
				if ratio := (max(a, b) + 0.05) / (min(a, b) + 0.05); ratio < c.limit {
					t.Errorf("%s: %s on %s has a contrast of %.2f, want at least %.1f", mode, c.front, back, ratio, c.limit)
				}
			}
		}
	}
}
