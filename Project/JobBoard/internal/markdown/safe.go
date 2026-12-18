package markdown

import (
	"net/url"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/renderer"
	goldmarkhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
)

const (
	safeRendererPriority = 100
	linkRel              = "noopener noreferrer nofollow"
)

type safeNodeRenderer struct{}

func (s safeNodeRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindRawHTML, s.renderRawHTML)
	reg.Register(ast.KindHTMLBlock, s.renderHTMLBlock)
	reg.Register(ast.KindLink, s.renderLink)
	reg.Register(ast.KindImage, s.renderImage)
	reg.Register(ast.KindAutoLink, s.renderAutoLink)
}

func (safeNodeRenderer) renderRawHTML(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	segments := node.(*ast.RawHTML).Segments
	for i := range segments.Len() {
		segment := segments.At(i)
		_, _ = w.Write(util.EscapeHTML(segment.Value(source)))
	}
	return ast.WalkSkipChildren, nil
}

func (safeNodeRenderer) renderHTMLBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.HTMLBlock)
	var text []byte
	lines := n.Lines()
	for i := range lines.Len() {
		line := lines.At(i)
		text = append(text, line.Value(source)...)
	}
	if n.HasClosure() {
		text = append(text, n.ClosureLine.Value(source)...)
	}
	_, _ = w.WriteString("<p>")
	_, _ = w.Write(util.EscapeHTML(trimTrailingNewlines(text)))
	_, _ = w.WriteString("</p>\n")
	return ast.WalkSkipChildren, nil
}

func (safeNodeRenderer) renderLink(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.Link)
	if !rendersAsAnchor(n, source) {
		return ast.WalkContinue, nil
	}
	if entering {
		openAnchor(w, n.Destination, n.Title)
	} else {
		_, _ = w.WriteString("</a>")
	}
	return ast.WalkContinue, nil
}

func (safeNodeRenderer) renderImage(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.Image)
	if !rendersAsAnchor(n, source) {
		return ast.WalkContinue, nil
	}
	if entering {
		openAnchor(w, n.Destination, n.Title)
		if !n.HasChildren() {
			_, _ = w.Write(util.EscapeHTML(n.Destination))
		}
	} else {
		_, _ = w.WriteString("</a>")
	}
	return ast.WalkContinue, nil
}

func (safeNodeRenderer) renderAutoLink(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.AutoLink)
	label := util.EscapeHTML(n.Label(source))
	if !rendersAsAnchor(n, source) {
		_, _ = w.Write(label)
		return ast.WalkSkipChildren, nil
	}
	openAnchor(w, n.URL(source), nil)
	_, _ = w.Write(label)
	_, _ = w.WriteString("</a>")
	return ast.WalkSkipChildren, nil
}

func openAnchor(w util.BufWriter, destination, title []byte) {
	_, _ = w.WriteString(`<a href="`)
	_, _ = w.Write(util.EscapeHTML(util.URLEscape(destination, true)))
	_, _ = w.WriteString(`"`)
	if len(title) > 0 {
		_, _ = w.WriteString(` title="`)
		goldmarkhtml.DefaultWriter.Write(w, title)
		_, _ = w.WriteString(`"`)
	}
	_, _ = w.WriteString(` rel="` + linkRel + `">`)
}

func rendersAsAnchor(n ast.Node, source []byte) bool {
	if !isAllowedDestination(destinationOf(n, source)) {
		return false
	}
	for p := n.Parent(); p != nil; p = p.Parent() {
		switch p.(type) {
		case *ast.Link, *ast.Image:
			if isAllowedDestination(destinationOf(p, source)) {
				return false
			}
		}
	}
	return true
}

func destinationOf(n ast.Node, source []byte) []byte {
	switch v := n.(type) {
	case *ast.Link:
		return v.Destination
	case *ast.Image:
		return v.Destination
	case *ast.AutoLink:
		if v.AutoLinkType != ast.AutoLinkURL {
			return nil
		}
		return v.URL(source)
	}
	return nil
}

func isAllowedDestination(destination []byte) bool {
	s := string(destination)
	lower := strings.ToLower(s)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Host != ""
}

func trimTrailingNewlines(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}
