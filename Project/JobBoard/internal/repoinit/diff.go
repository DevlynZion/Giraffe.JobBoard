package repoinit

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

const (
	diffContext = 3
	diffLimit   = 4_000_000
)

type diffLine struct {
	sign byte
	text string
}

func unifiedDiff(oldName, newName, before, after string) string {
	lines := diffLines(splitLines(before), splitLines(after))
	var out strings.Builder
	oldLine, newLine := 1, 1
	for i := 0; i < len(lines); {
		if lines[i].sign == ' ' {
			i, oldLine, newLine = i+1, oldLine+1, newLine+1
			continue
		}
		start := max(0, i-diffContext)
		end := hunkEnd(lines, i)
		oldStart, newStart := oldLine-(i-start), newLine-(i-start)
		if out.Len() == 0 {
			fmt.Fprintf(&out, "--- %s\n+++ %s\n", oldName, newName)
		}
		writeHunk(&out, lines[start:end], oldStart, newStart)
		for ; i < end; i++ {
			if lines[i].sign != '+' {
				oldLine++
			}
			if lines[i].sign != '-' {
				newLine++
			}
		}
	}
	return out.String()
}

func hunkEnd(lines []diffLine, from int) int {
	last := from
	for i := from; i < len(lines) && i-last <= 2*diffContext; i++ {
		if lines[i].sign != ' ' {
			last = i
		}
	}
	return min(len(lines), last+diffContext+1)
}

func writeHunk(out *strings.Builder, lines []diffLine, oldStart, newStart int) {
	oldCount, newCount := 0, 0
	for _, line := range lines {
		if line.sign != '+' {
			oldCount++
		}
		if line.sign != '-' {
			newCount++
		}
	}
	if oldCount == 0 {
		oldStart--
	}
	if newCount == 0 {
		newStart--
	}
	fmt.Fprintf(out, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
	for _, line := range lines {
		out.WriteByte(line.sign)
		out.WriteString(visible(line.text))
		if !strings.HasSuffix(line.text, "\n") {
			out.WriteString("\n\\ No newline at end of file\n")
		}
	}
}

func visible(text string) string {
	if sanitize.Terminal(text) == text {
		return text
	}
	var out strings.Builder
	for _, char := range text {
		if s := string(char); sanitize.Terminal(s) == s {
			out.WriteString(s)
		} else {
			out.WriteString(strings.Trim(strconv.QuoteRuneToASCII(char), "'"))
		}
	}
	return out.String()
}

func splitLines(text string) []string {
	var lines []string
	for line := range strings.Lines(text) {
		lines = append(lines, line)
	}
	return lines
}

func diffLines(before, after []string) []diffLine {
	var head, tail []diffLine
	for len(before) > 0 && len(after) > 0 && before[0] == after[0] {
		head = append(head, diffLine{' ', before[0]})
		before, after = before[1:], after[1:]
	}
	common := 0
	for common < min(len(before), len(after)) && before[len(before)-1-common] == after[len(after)-1-common] {
		common++
	}
	for _, line := range before[len(before)-common:] {
		tail = append(tail, diffLine{' ', line})
	}
	before, after = before[:len(before)-common], after[:len(after)-common]
	return append(append(head, diffMiddle(before, after)...), tail...)
}

func diffMiddle(before, after []string) []diffLine {
	var lines []diffLine
	i, j := 0, 0
	if len(before)*len(after) <= diffLimit {
		width := len(after) + 1
		longest := make([]int, (len(before)+1)*width)
		for i := len(before) - 1; i >= 0; i-- {
			for j := len(after) - 1; j >= 0; j-- {
				if before[i] == after[j] {
					longest[i*width+j] = longest[(i+1)*width+j+1] + 1
				} else {
					longest[i*width+j] = max(longest[(i+1)*width+j], longest[i*width+j+1])
				}
			}
		}
		for i < len(before) && j < len(after) {
			switch {
			case before[i] == after[j]:
				lines = append(lines, diffLine{' ', before[i]})
				i, j = i+1, j+1
			case longest[(i+1)*width+j] >= longest[i*width+j+1]:
				lines = append(lines, diffLine{'-', before[i]})
				i++
			default:
				lines = append(lines, diffLine{'+', after[j]})
				j++
			}
		}
	}
	for ; i < len(before); i++ {
		lines = append(lines, diffLine{'-', before[i]})
	}
	for ; j < len(after); j++ {
		lines = append(lines, diffLine{'+', after[j]})
	}
	return lines
}
