package main

import (
	"strings"
	"testing"
)

// TestMarkdownHTML renders what agents write. HTML shows as text, only web and
// mail addresses become links, and an image becomes a link.
func TestMarkdownHTML(t *testing.T) {
	const linked = `" target="_blank">`
	for source, want := range map[string]string{
		"Use **both** `<a>` parts":      "<p>Use <strong>both</strong> <code>&lt;a&gt;</code> parts</p>",
		"~~old~~":                       "<p><del>old</del></p>",
		"```go\nif a < b {\n```":        "<pre><code class=\"language-go\">if a &lt; b {\n</code></pre>",
		"Set <b onclick=\"x()\">it":     "<p>Set &lt;b onclick=&quot;x()&quot;&gt;it</p>",
		"<script>\nalert(1)\n</script>": "<pre><code>&lt;script&gt;\nalert(1)\n&lt;/script&gt;</code></pre>",
		"<!-- a\n\nb -->":               "<pre><code>&lt;!-- a\n\nb --&gt;</code></pre>",

		"[a](https://example.com/?b=1&c=\"2\")": `<p><a href="https://example.com/?b=1&amp;c=%222%22` + linked + "a</a></p>",
		"[a](mailto:a@example.com)":             `<p><a href="mailto:a@example.com` + linked + "a</a></p>",
		"[a *b*](HTTP://example.com 'title')":   `<p><a href="HTTP://example.com` + linked + "a <em>b</em></a></p>",
		"See https://example.com/a.":            `<p>See <a href="https://example.com/a` + linked + "https://example.com/a</a>.</p>",
		"<a@example.com>":                       `<p><a href="mailto:a@example.com` + linked + "a@example.com</a></p>",

		"[a](javascript:alert(1))":                 "<p>a</p>",
		"[a](javascript&colon;alert(1))":           "<p>a</p>",
		"[a](&#106;avascript:alert(1))":            "<p>a</p>",
		"[a](data:text/html,b)":                    "<p>a</p>",
		"[main.go](/srv/widgets/main.go)":          "<p>main.go</p>",
		"[a](//example.com)":                       "<p>a</p>",
		"<javascript:alert(1)>":                    "<p>javascript:alert(1)</p>",
		"[a][b]\n\n[b]: javascript&colon;alert(1)": "<p>a</p>",

		"![A *part*](https://example.com/p.png)": `<p><a href="https://example.com/p.png` + linked +
			"A <em>part</em></a></p>",
		"![](https://example.com/p.png)":         `<p><a href="https://example.com/p.png` + linked + "Image</a></p>",
		"![a](data:image/png;base64,AAAA)":       "<p>a</p>",
		"![a](javascript&colon;alert(1))":        "<p>a</p>",
		"[![a](https://b.test)](https://c.test)": `<p><a href="https://c.test` + linked + "a</a></p>",
		"[![a](https://b.test)](docs)":           `<p><a href="https://b.test` + linked + "a</a></p>",
		"![[a](https://b.test)](https://c.test)": `<p><a href="https://c.test` + linked + "a</a></p>",

		"[a]: https://example.com": "[a]: https://example.com",
	} {
		if got := strings.TrimSpace(string(markdownHTML(source))); got != want {
			t.Errorf("%q:\n got %s\nwant %s", source, got, want)
		}
	}

	// The content policy blocks inline styles.
	table := string(markdownHTML("| a | b |\n| --- | ---: |\n| 1 | 2 |"))
	requireInOrder(t, table, "<table>", `<th align="right">b</th>`, `<td align="right">2</td>`)
	if strings.Contains(table, "style=") {
		t.Errorf("inline styles in %s", table)
	}
}
