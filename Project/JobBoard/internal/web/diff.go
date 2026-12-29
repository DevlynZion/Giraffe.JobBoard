package web

import (
	"fmt"
	"strings"
)

const (
	diffSame    = "same"
	diffRemoved = "removed"
	diffAdded   = "added"
	diffGap     = "gap"

	diffContext  = 3
	diffMaxCells = 1 << 21
)

type diffLine struct {
	Kind string
	Text string
}

func diffLines(before, after string) []diffLine {
	a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	out := appendLines(nil, diffSame, a[:head])
	out = append(out, diffMiddle(a[head:len(a)-tail], b[head:len(b)-tail])...)
	return foldSame(appendLines(out, diffSame, a[len(a)-tail:]))
}

func diffMiddle(a, b []string) []diffLine {
	if len(a)*len(b) > diffMaxCells {
		return appendLines(appendLines(nil, diffRemoved, a), diffAdded, b)
	}
	width := len(b) + 1
	common := make([]int, (len(a)+1)*width)
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				common[i*width+j] = common[(i+1)*width+j+1] + 1
			} else {
				common[i*width+j] = max(common[(i+1)*width+j], common[i*width+j+1])
			}
		}
	}
	var out []diffLine
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			out = append(out, diffLine{diffSame, a[i]})
			i++
			j++
		case common[(i+1)*width+j] >= common[i*width+j+1]:
			out = append(out, diffLine{diffRemoved, a[i]})
			i++
		default:
			out = append(out, diffLine{diffAdded, b[j]})
			j++
		}
	}
	return appendLines(appendLines(out, diffRemoved, a[i:]), diffAdded, b[j:])
}

func appendLines(out []diffLine, kind string, lines []string) []diffLine {
	for _, line := range lines {
		out = append(out, diffLine{kind, line})
	}
	return out
}

func foldSame(lines []diffLine) []diffLine {
	var out []diffLine
	for start := 0; start < len(lines); {
		end := start
		for end < len(lines) && lines[end].Kind == diffSame {
			end++
		}
		if end == start {
			out = append(out, lines[start])
			start++
			continue
		}
		from, to := start+diffContext, end-diffContext
		if start == 0 {
			from = 0
		}
		if end == len(lines) {
			to = end
		}
		if hidden := to - from; hidden > 1 {
			out = append(out, lines[start:from]...)
			out = append(out, diffLine{diffGap, fmt.Sprintf("%d unchanged lines", hidden)})
			out = append(out, lines[to:end]...)
		} else {
			out = append(out, lines[start:end]...)
		}
		start = end
	}
	return out
}
