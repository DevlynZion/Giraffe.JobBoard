package output

import (
	"io"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

func (p *Printer) Prompt(text string) {
	_, _ = io.WriteString(p.stderr, sanitize.Terminal(lineSeparators.Replace(text)))
}
