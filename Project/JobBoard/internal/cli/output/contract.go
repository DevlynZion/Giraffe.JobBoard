package output

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

type contractData struct {
	Version string          `json:"version"`
	Codes   []contractEntry `json:"codes"`
}

type contractEntry struct {
	Code       contract.Code   `json:"code"`
	ExitCode   int             `json:"exit_code"`
	HTTPStatus int             `json:"http_status,omitempty"`
	Source     contract.Source `json:"source"`
	Meaning    string          `json:"meaning"`
}

func (p *Printer) Contract() error {
	data := contractData{Version: contract.ContractVersion}
	for _, e := range contract.Table() {
		data.Codes = append(data.Codes, contractEntry{e.Code, e.ExitCode, e.HTTPStatus, e.Source, e.Description})
		if e.Code == contract.OK {
			data.Codes = append(data.Codes, contractEntry{
				Code: contract.Unexpected, ExitCode: contract.ExitUnexpected,
				Source: contract.SourceClient, Meaning: contract.UnexpectedDescription,
			})
		}
	}
	var b strings.Builder
	b.WriteString("Contract version " + data.Version + "\n")
	table := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "EXIT\tCODE\tMEANING")
	for _, e := range data.Codes {
		_, _ = fmt.Fprintf(table, "%d\t%s\t%s\n", e.ExitCode, e.Code, e.Meaning)
	}
	_ = table.Flush()
	return p.result(b.String(), data)
}
