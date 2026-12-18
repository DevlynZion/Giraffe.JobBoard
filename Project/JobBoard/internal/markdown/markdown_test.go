package markdown

import (
	"strings"
	"testing"
)

func render(src string) string {
	return string(NewRenderer(0).Render(src))
}

func assertContains(t *testing.T, out, want string) {
	t.Helper()
	if !strings.Contains(out, want) {
		t.Errorf("output does not contain %q:\n%s", want, out)
	}
}

func assertNotContains(t *testing.T, out, unwanted string) {
	t.Helper()
	if strings.Contains(strings.ToLower(out), strings.ToLower(unwanted)) {
		t.Errorf("output contains %q:\n%s", unwanted, out)
	}
}

func TestRenderEscapesScriptTags(t *testing.T) {
	out := render("before <script>alert(1)</script> after")
	assertNotContains(t, out, "<script")
	assertContains(t, out, "&lt;script&gt;alert(1)&lt;/script&gt;")
}

func TestRenderEscapesScriptBlock(t *testing.T) {
	out := render("<script>\nalert(1)\n</script>\n")
	assertNotContains(t, out, "<script")
	assertContains(t, out, "<p>&lt;script&gt;\nalert(1)\n&lt;/script&gt;</p>")
}

func TestRenderEscapesImgOnerror(t *testing.T) {
	out := render(`look <img src=x onerror="alert(1)">`)
	assertNotContains(t, out, "<img")
	assertContains(t, out, "&lt;img src=x onerror=&quot;alert(1)&quot;&gt;")
}

func TestRenderEscapesInlineHTMLInsteadOfDroppingIt(t *testing.T) {
	out := render("a <b onclick=\"x()\">bold</b> word")
	assertNotContains(t, out, "<b ")
	assertNotContains(t, out, "raw HTML omitted")
	assertContains(t, out, "&lt;b onclick=&quot;x()&quot;&gt;bold&lt;/b&gt;")
}

func TestRenderEscapesHTMLBlock(t *testing.T) {
	out := render("<div class=\"x\">\nhello\n</div>\n")
	assertNotContains(t, out, "<div")
	assertContains(t, out, "&lt;div class=&quot;x&quot;&gt;\nhello\n&lt;/div&gt;")
}

func TestRenderEscapesHTMLComment(t *testing.T) {
	out := render("<!-- hidden -->\n")
	assertNotContains(t, out, "<!--")
	assertContains(t, out, "&lt;!-- hidden --&gt;")
}

func TestRenderHTTPSLinkIsALink(t *testing.T) {
	out := render("[site](https://example.com/a?b=1)")
	assertContains(t, out, `<a href="https://example.com/a?b=1" rel="noopener noreferrer nofollow">site</a>`)
}

func TestRenderHTTPLinkIsALink(t *testing.T) {
	out := render("[site](HTTP://example.com)")
	assertContains(t, out, `<a href="HTTP://example.com" rel="noopener noreferrer nofollow">site</a>`)
}

func TestRenderLinkTitleIsEscaped(t *testing.T) {
	out := render(`[site](https://example.com "a \"q\" <b>")`)
	assertContains(t, out, `title="a &quot;q&quot; &lt;b&gt;"`)
}

func TestRenderDisallowedLinksArePlainText(t *testing.T) {
	cases := map[string]string{
		"javascript":        "[click](javascript:alert(1))",
		"mixed case":        "[click](JaVaScRiPt:alert(1))",
		"entity encoded":    "[click](javascript&#58;alert(1))",
		"data":              "[click](data:text/html;base64,PHNjcmlwdD4=)",
		"vbscript":          "[click](vbscript:msgbox)",
		"file":              "[click](file:///etc/passwd)",
		"relative":          "[click](/admin)",
		"protocol relative": "[click](//evil.example)",
		"fragment":          "[click](#top)",
		"mailto":            "[click](mailto:a@b.example)",
		"no host":           "[click](https:///path)",
		"reference":         "[click][r]\n\n[r]: javascript:alert(1)",
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			out := render(src)
			assertNotContains(t, out, "<a")
			assertNotContains(t, out, "href")
			assertContains(t, out, "<p>click</p>")
		})
	}
}

func TestRenderImagesAreLinksNotImages(t *testing.T) {
	out := render("![a *pixel*](https://tracker.example/p.gif)")
	assertNotContains(t, out, "<img")
	assertContains(t, out, `<a href="https://tracker.example/p.gif" rel="noopener noreferrer nofollow">a <em>pixel</em></a>`)
}

func TestRenderImageWithoutAltShowsItsURL(t *testing.T) {
	out := render("![](https://example.com/p.png)")
	assertContains(t, out, `<a href="https://example.com/p.png" rel="noopener noreferrer nofollow">https://example.com/p.png</a>`)
}

func TestRenderDisallowedImageIsPlainText(t *testing.T) {
	out := render("![alt](javascript:alert(1)) ![b](data:image/png;base64,AAAA)")
	assertNotContains(t, out, "<a")
	assertNotContains(t, out, "<img")
	assertContains(t, out, "<p>alt b</p>")
}

func TestRenderLinkedImageDoesNotNestAnchors(t *testing.T) {
	out := render("[![img](https://i.example/a.png)](https://l.example)")
	if strings.Count(out, "<a ") != 1 {
		t.Fatalf("want exactly one anchor:\n%s", out)
	}
	assertContains(t, out, `<a href="https://l.example" rel="noopener noreferrer nofollow">img</a>`)
}

func TestRenderAutolinks(t *testing.T) {
	out := render("<https://a.example> and https://b.example/x and www.c.example")
	assertContains(t, out, `<a href="https://a.example" rel="noopener noreferrer nofollow">https://a.example</a>`)
	assertContains(t, out, `<a href="https://b.example/x" rel="noopener noreferrer nofollow">https://b.example/x</a>`)
	assertContains(t, out, `<a href="http://www.c.example" rel="noopener noreferrer nofollow">www.c.example</a>`)
}

func TestRenderNonHTTPAutolinksArePlainText(t *testing.T) {
	out := render("<javascript:alert(1)> <mailto:a@b.example> a@b.example ftp://f.example/x")
	assertNotContains(t, out, "<a")
	assertContains(t, out, "<p>javascript:alert(1) mailto:a@b.example a@b.example ftp://f.example/x</p>")
}

func TestRenderGFMFeatures(t *testing.T) {
	out := render("| a | b |\n|:--|--:|\n| 1 | 2 |\n\n~~old~~\n\n- [x] done\n- [ ] todo\n")
	assertContains(t, out, "<table>")
	assertContains(t, out, `<th style="text-align:left">a</th>`)
	assertContains(t, out, "<del>old</del>")
	assertContains(t, out, `<input checked="" disabled="" type="checkbox"> done`)
	assertContains(t, out, `<input disabled="" type="checkbox"> todo`)
}

func TestRenderCodeIsEscaped(t *testing.T) {
	out := render("`<b>` and\n\n```html\n<script>x</script>\n```\n")
	assertNotContains(t, out, "<script")
	assertContains(t, out, "<code>&lt;b&gt;</code>")
	assertContains(t, out, `<code class="language-html">&lt;script&gt;x&lt;/script&gt;`)
}

func TestRenderPackageFunctionUsesDefaultRenderer(t *testing.T) {
	src := "*hello* [x](https://example.com)"
	if got, want := Render(src), NewRenderer(0).Render(src); got != want {
		t.Fatalf("Render = %q, want %q", got, want)
	}
}
