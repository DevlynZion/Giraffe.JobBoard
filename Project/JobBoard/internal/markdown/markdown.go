package markdown

import (
	"bytes"
	"crypto/sha256"
	"html"
	"html/template"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

const DefaultCacheSize = 1000

type Renderer struct {
	md    goldmark.Markdown
	cache *lruCache
}

func NewRenderer(cacheSize int) *Renderer {
	md := goldmark.New(
		goldmark.WithExtensions(
			extension.NewTable(extension.WithTableCellAlignMethod(extension.TableCellAlignAttribute)),
			extension.Strikethrough,
			extension.TaskList,
			extension.Linkify,
		),
		goldmark.WithRendererOptions(
			renderer.WithNodeRenderers(util.Prioritized(safeNodeRenderer{}, safeRendererPriority)),
		),
	)
	return &Renderer{md: md, cache: newLRUCache(cacheSize)}
}

func (r *Renderer) Render(src string) template.HTML {
	key := sha256.Sum256([]byte(src))
	if out, ok := r.cache.get(key); ok {
		return out
	}
	var buf bytes.Buffer
	rendered := "<p>" + html.EscapeString(src) + "</p>\n"
	if err := r.md.Convert([]byte(src), &buf); err == nil {
		rendered = buf.String()
	}
	out := template.HTML(rendered)
	r.cache.add(key, out)
	return out
}

var defaultRenderer = NewRenderer(DefaultCacheSize)

func Render(src string) template.HTML {
	return defaultRenderer.Render(src)
}
