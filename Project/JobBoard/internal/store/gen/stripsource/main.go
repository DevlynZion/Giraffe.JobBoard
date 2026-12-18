package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"regexp"
)

var sourceLine = regexp.MustCompile(`(?m)^// source: [^\r\n]*\r?\n`)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: stripsource <folder>")
		os.Exit(2)
	}
	if err := stripFolder(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "stripsource:", err)
		os.Exit(1)
	}
}

func stripFolder(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	files, err := fs.Glob(root.FS(), "*.go")
	if err != nil {
		return err
	}
	for _, file := range files {
		if err := stripFile(root, file); err != nil {
			return err
		}
	}
	return nil
}

func stripFile(root *os.Root, file string) error {
	data, err := root.ReadFile(file)
	if err != nil {
		return err
	}
	stripped := sourceLine.ReplaceAll(data, nil)
	if bytes.Equal(stripped, data) {
		return nil
	}
	info, err := root.Stat(file)
	if err != nil {
		return err
	}
	return root.WriteFile(file, stripped, info.Mode().Perm())
}
