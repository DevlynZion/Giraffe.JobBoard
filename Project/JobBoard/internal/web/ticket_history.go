package web

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

var interfaceNames = map[string]string{
	string(write.InterfaceCLI):    "command line",
	string(write.InterfaceTUI):    "terminal UI",
	string(write.InterfaceWeb):    "web UI",
	string(write.InterfaceAPI):    "API",
	string(write.InterfaceHelper): "heartbeat helper",
	string(write.InterfaceSystem): "system",
}

var internalFields = []string{"id", "blob", "position", "rank", "pull_request"}

type historyRow struct {
	ID       int64
	At       time.Time
	Who      string
	Kind     string
	Via      string
	What     string
	Old      string
	New      string
	Redacted bool
}

func historyRowOf(e ticket.HistoryEntry) historyRow {
	row := historyRow{
		ID:       e.ID,
		At:       e.At,
		Who:      "JobBoard",
		Kind:     "system",
		Via:      interfaceNames[e.Interface],
		What:     e.Message,
		Old:      historyValue(e.OldValue),
		New:      historyValue(e.NewValue),
		Redacted: e.Redacted,
	}
	if e.Actor != nil {
		row.Who, row.Kind = e.Actor.Name, e.Actor.Kind
	}
	if row.Via == "" {
		row.Via = e.Interface
	}
	if row.What == "" {
		row.What = e.Action
	}
	return row
}

func historyValue(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return string(raw)
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		value := historyValue(fields[name])
		if value == "" || slices.Contains(internalFields, name) {
			continue
		}
		if name != "text" && name != "value" {
			value = name + ": " + value
		}
		out = append(out, value)
	}
	return strings.Join(out, ", ")
}
