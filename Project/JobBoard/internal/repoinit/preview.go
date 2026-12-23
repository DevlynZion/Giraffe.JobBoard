package repoinit

import (
	"fmt"
	"strings"
)

func (op Operation) Diff() string {
	oldName, newName := "a/"+op.Path, "b/"+op.Path
	if !op.before.exists {
		oldName = "/dev/null"
	}
	if !op.after.exists {
		newName = "/dev/null"
	}
	return unifiedDiff(visible(oldName), visible(newName), toLF(string(op.before.content)), toLF(string(op.after.content)))
}

func (p Plan) Preview() string {
	var out strings.Builder
	if p.Empty() {
		out.WriteString("Nothing to change.\n")
	}
	for _, op := range p.Operations {
		fmt.Fprintf(&out, "%-14s  %s", op.Action, visible(op.Path))
		switch op.Conflict {
		case ConflictModified:
			out.WriteString(" (modified by hand; needs confirmation)")
		case ConflictUnmanaged:
			out.WriteString(" (not managed by JobBoard; needs confirmation)")
		}
		out.WriteByte('\n')
	}
	for _, name := range p.Kept {
		fmt.Fprintf(&out, "%-14s  %s (not managed by JobBoard)\n", "keep", visible(name))
	}
	for _, op := range p.NeedsConfirmation() {
		out.WriteByte('\n')
		out.WriteString(op.Diff())
	}
	return out.String()
}
