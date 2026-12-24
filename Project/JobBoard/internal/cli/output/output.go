package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

type Printer struct {
	JSON  bool
	Quiet bool
	ASCII bool

	stdout  io.Writer
	stderr  io.Writer
	actedAs string
}

type success struct {
	Contract string `json:"contract"`
	OK       bool   `json:"ok"`
	ActedAs  string `json:"acted_as,omitempty"`
	Data     any    `json:"data"`
}

func New(stdout, stderr io.Writer) *Printer {
	return &Printer{stdout: stdout, stderr: stderr}
}

func (p *Printer) As(account string) *Printer {
	acting := *p
	acting.actedAs = account
	return &acting
}

func (p *Printer) Message(text string, data any) error {
	return p.result(block(text)+"\n", data)
}

type reported struct {
	error
}

func (r reported) Unwrap() error {
	return r.error
}

func (p *Printer) Failed(text string, data any, failed error) error {
	var err error
	if p.JSON {
		err = p.writeJSON(failure{
			Contract: contract.ContractVersion,
			ActedAs:  p.actedAs,
			Data:     data,
			Error:    failureBody{Code: CodeOf(failed), Message: failed.Error(), Details: detailsOf(failed)},
		})
	} else {
		err = p.result(block(text)+"\n", nil)
	}
	if err != nil {
		return err
	}
	return reported{failed}
}

func (p *Printer) Notice(text string) {
	if p.Quiet {
		return
	}
	_, _ = fmt.Fprintf(p.stderr, "notice: %s\n", line(text))
}

func (p *Printer) Warning(text string) {
	_, _ = fmt.Fprintf(p.stderr, "warning: %s\n", line(text))
}

func (p *Printer) Ask(question string) {
	_, _ = fmt.Fprintf(p.stderr, "%s [y/N] ", line(question))
}

func (p *Printer) result(text string, data any) error {
	if p.JSON {
		return p.writeJSON(success{Contract: contract.ContractVersion, OK: true, ActedAs: p.actedAs, Data: data})
	}
	if p.actedAs != "" {
		text += "as " + line(p.actedAs) + "\n"
	}
	_, err := io.WriteString(p.stdout, text)
	return err
}

func (p *Printer) writeJSON(envelope any) error {
	var raw bytes.Buffer
	enc := json.NewEncoder(&raw)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(envelope); err != nil {
		return err
	}
	_, err := io.WriteString(p.stdout, escapeControls(raw.String()))
	return err
}

func escapeControls(encoded string) string {
	var b strings.Builder
	b.Grow(len(encoded))
	for _, r := range encoded {
		if r >= 0x7f && r <= 0x9f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			fmt.Fprintf(&b, `\u%04x`, r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

var lineSeparators = strings.NewReplacer("\u2028", "\n", "\u2029", "\n")

func line(s string) string {
	return sanitize.Line(lineSeparators.Replace(s))
}

func block(s string) string {
	return strings.TrimRight(sanitize.Terminal(lineSeparators.Replace(s)), "\n")
}
