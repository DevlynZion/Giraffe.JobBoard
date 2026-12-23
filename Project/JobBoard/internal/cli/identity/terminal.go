package identity

import (
	"os"

	"github.com/mattn/go-isatty"
)

func InteractiveTerminal() bool {
	return isTerminal(os.Stdin) && isTerminal(os.Stdout)
}

func isTerminal(file *os.File) bool {
	return isatty.IsTerminal(file.Fd()) || isatty.IsCygwinTerminal(file.Fd())
}

func OutputTerminal() bool {
	return isTerminal(os.Stdout)
}
