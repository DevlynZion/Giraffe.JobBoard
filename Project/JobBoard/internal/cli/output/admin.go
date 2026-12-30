package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

const day = 24 * time.Hour

func (p *Printer) Settings(settings []client.Setting) error {
	rows := make([][]string, 0, len(settings))
	for _, s := range settings {
		rows = append(rows, settingRow(s))
	}
	return p.result(tableText("", rows), listOf(client.Page[client.Setting]{Items: settings}))
}

func (p *Printer) Setting(setting client.Setting) error {
	return p.result(tableText("", [][]string{settingRow(setting)}), setting)
}

func settingRow(s client.Setting) []string {
	return []string{s.Key, SettingValue(s), s.Source}
}

func SettingValue(s client.Setting) string {
	raw := string(s.Value)
	if strings.HasSuffix(s.Key, "_ms") {
		ms, err := strconv.ParseInt(raw, 10, 64)
		if err == nil && ms >= 0 && ms <= math.MaxInt64/int64(time.Millisecond) {
			return Span(time.Duration(ms) * time.Millisecond)
		}
	}
	var text string
	if json.Unmarshal(s.Value, &text) == nil {
		return text
	}
	return raw
}

func Span(d time.Duration) string {
	if d == 0 {
		return "0"
	}
	if d%day == 0 {
		return fmt.Sprintf("%dd", d/day)
	}
	text := d.String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}

func (p *Printer) Catalogue(products []client.CatalogueProduct) error {
	data := listOf(client.Page[client.CatalogueProduct]{Items: products})
	if len(data.Items) == 0 {
		return p.result("No AI products.\n", data)
	}
	var rows [][]string
	for i, product := range data.Items {
		if product.Models == nil {
			data.Items[i].Models = []client.AIModel{}
		}
		rows = append(rows, []string{product.Key, product.Source, product.State, product.DisplayName})
		for _, m := range product.Models {
			rows = append(rows, []string{product.Key + " " + m.Key, m.Source, m.State, m.DisplayName})
		}
	}
	return p.result(tableText("", rows), data)
}

func (p *Printer) Boards(boards []client.Board) error {
	return printList(p, "board", client.Page[client.Board]{Items: boards}, func(b client.Board) []string {
		row := []string{b.Key, "default branch " + b.DefaultBranch}
		if b.Archived {
			row = append(row, "archived "+stamp(b.ArchivedAt))
		}
		return append(row, b.Name)
	})
}

func (p *Printer) Board(b client.Board) error {
	facts := []string{b.Key + " " + b.Name, "default branch: " + b.DefaultBranch}
	if b.Archived {
		facts = append(facts, "archived: "+stamp(b.ArchivedAt))
	}
	if b.KeyEditable {
		facts = append(facts, "key: can change until the first ticket")
	}
	facts = append(facts, "created: "+stamp(b.CreatedAt))
	var text strings.Builder
	for _, fact := range facts {
		text.WriteString(line(fact) + "\n")
	}
	return p.result(text.String(), b)
}

func (p *Printer) ClearoutPreview(preview client.ClearoutPreview) error {
	return p.result(ClearoutPreviewText(preview), preview)
}

func ClearoutPreviewText(preview client.ClearoutPreview) string {
	if preview.Tickets == 0 && preview.Epics == 0 {
		when := ""
		if !preview.All {
			when = ", closed before " + stamp(preview.ClosedBefore)
		}
		return "Nothing to clear out on board " + line(preview.Board) + when + "\n"
	}
	return line(preview.Description) + "\n" +
		"oldest closed " + stamp(preview.OldestClosedAt) + ", newest closed " + stamp(preview.NewestClosedAt) + "\n"
}

func ClearoutCounts(tickets, epics int64) string {
	switch {
	case epics == 0:
		return counted(tickets, "ticket")
	case tickets == 0:
		return counted(epics, "epic")
	}
	return counted(tickets, "ticket") + " and " + counted(epics, "epic")
}

func counted(n int64, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func (p *Printer) SecurityLog(page client.Page[client.SecurityLogEntry]) error {
	return printList(p, "event", page, func(e client.SecurityLogEntry) []string {
		board := "-"
		if e.Board != "" {
			board = "board " + e.Board
		}
		return []string{stamp(e.At), e.Event, orDash(e.Account), orDash(origin(e)), board, orDash(compactJSON(e.Details))}
	})
}

func origin(e client.SecurityLogEntry) string {
	var parts []string
	if e.Interface != "" {
		parts = append(parts, e.Interface)
	}
	if e.TokenID != 0 {
		parts = append(parts, fmt.Sprintf("token %d", e.TokenID))
	}
	if e.SessionID != 0 {
		parts = append(parts, fmt.Sprintf("session %d", e.SessionID))
	}
	if e.SourceIP != "" {
		parts = append(parts, e.SourceIP)
	}
	return strings.Join(parts, ", ")
}

func compactJSON(raw json.RawMessage) string {
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return string(raw)
	}
	return sanitize.EscapeJSON(compact.String())
}
