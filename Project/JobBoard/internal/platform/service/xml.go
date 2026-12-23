package service

import (
	"encoding/xml"
	"strings"
)

func escapeXML(text string) string {
	var out strings.Builder
	_ = xml.EscapeText(&out, []byte(text))
	return out.String()
}
