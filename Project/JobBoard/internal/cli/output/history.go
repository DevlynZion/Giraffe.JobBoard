package output

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

var quotedEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

func (p *Printer) History(page client.Page[client.ActivityEntry]) error {
	return printList(p, "change", page, func(e client.ActivityEntry) []string {
		actor := "system"
		if e.Actor != nil {
			actor = e.Actor.Name + " (" + e.Actor.Kind + ")"
		}
		return []string{strconv.FormatInt(e.ID, 10), stamp(e.At), actor, e.Interface, e.Action, changeText(e)}
	})
}

func changeText(e client.ActivityEntry) string {
	text := e.Field
	if !e.Redacted && (e.OldValue != nil || e.NewValue != nil) {
		if text != "" {
			text += ": "
		}
		text += valueText(e.OldValue) + " → " + valueText(e.NewValue)
	}
	if e.Message == "" {
		return orDash(text)
	}
	if text == "" {
		return e.Message
	}
	return text + " (" + e.Message + ")"
}

func valueText(raw json.RawMessage) string {
	if raw == nil {
		return "-"
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return `"` + quotedEscaper.Replace(line(text)) + `"`
	}
	var long map[string]string
	if json.Unmarshal(raw, &long) == nil && len(long) == 1 && long["blob"] != "" {
		return long["blob"]
	}
	return compactJSON(raw)
}
