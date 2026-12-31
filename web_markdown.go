package main

import (
	"bytes"
	"html/template"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

// webMarkdown renders the replies of agents as HTML. Table cells are aligned
// with an attribute, as the content policy blocks inline styles.
var webMarkdown = goldmark.New(
	goldmark.WithExtensions(
		extension.NewTable(extension.WithTableCellAlignMethod(extension.TableCellAlignAttribute)),
		extension.Strikethrough,
		extension.Linkify,
		extension.TaskList,
	),
	goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(webNodes{}, 100))),
)

// markdownHTML renders Markdown for a page. If nothing comes out of it, the page
// shows the source.
func markdownHTML(source string) template.HTML {
	var content bytes.Buffer
	if err := webMarkdown.Convert([]byte(source), &content); err != nil || content.Len() == 0 {
		return template.HTML(template.HTMLEscapeString(source)) //nolint:gosec // it is escaped
	}
	return template.HTML(content.String()) //nolint:gosec // goldmark and webNodes escape the source
}

// webNodes renders the parts of a reply that could run code or load something.
// An image becomes a link, as loading it could send data to another site. A
// link to anything but a web or mail address becomes text, and HTML shows as it
// was written.
type webNodes struct{}

func (webNodes) RegisterFuncs(register renderer.NodeRendererFuncRegisterer) {
	register.Register(ast.KindLink, renderWebLink)
	register.Register(ast.KindImage, renderWebLink)
	register.Register(ast.KindAutoLink, renderWebAutoLink)
	register.Register(ast.KindRawHTML, renderInlineHTML)
	register.Register(ast.KindHTMLBlock, renderHTMLBlock)
}

func renderWebLink(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	address := linkAddress(node)
	linked := isWebAddress(address) && !isInLink(node)
	if entering && linked {
		openWebLink(w, address)
	}
	if entering && node.Kind() == ast.KindImage && !node.HasChildren() {
		_, _ = w.WriteString("Image")
	}
	if !entering && linked {
		_, _ = w.WriteString("</a>")
	}
	return ast.WalkContinue, nil
}

func renderWebAutoLink(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}

	n := node.(*ast.AutoLink)
	address := util.URLEscape(n.URL(source), false)
	if n.AutoLinkType == ast.AutoLinkEmail && !isWebAddress(address) {
		address = append([]byte("mailto:"), address...)
	}
	label := util.EscapeHTML(n.Label(source))
	if !isWebAddress(address) || isInLink(node) {
		_, _ = w.Write(label)
		return ast.WalkContinue, nil
	}

	openWebLink(w, address)
	_, _ = w.Write(label)
	_, _ = w.WriteString("</a>")
	return ast.WalkContinue, nil
}

func openWebLink(w util.BufWriter, address []byte) {
	_, _ = w.WriteString(`<a href="`)
	_, _ = w.Write(util.EscapeHTML(address))
	_, _ = w.WriteString(`" target="_blank">`)
}

func isWebAddress(address []byte) bool {
	lower := strings.ToLower(string(address))
	return strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "mailto:")
}

// linkAddress returns where a link or an image leads, or nil for another node.
func linkAddress(node ast.Node) []byte {
	switch n := node.(type) {
	case *ast.Link:
		return util.URLEscape(n.Destination, true)
	case *ast.Image:
		return util.URLEscape(n.Destination, true)
	}
	return nil
}

// isInLink reports whether a node is in the text of a link that the page shows,
// where HTML allows no other link.
func isInLink(node ast.Node) bool {
	for parent := node.Parent(); parent != nil; parent = parent.Parent() {
		if isWebAddress(linkAddress(parent)) {
			return true
		}
	}
	return false
}

func renderInlineHTML(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		_, _ = w.Write(util.EscapeHTML(node.(*ast.RawHTML).Segments.Value(source)))
	}
	return ast.WalkSkipChildren, nil
}

func renderHTMLBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}

	n := node.(*ast.HTMLBlock)
	_, _ = w.WriteString("<pre><code>")
	_, _ = w.Write(util.EscapeHTML(n.Lines().Value(source)))
	if n.HasClosure() {
		_, _ = w.Write(util.EscapeHTML(n.ClosureLine.Value(source)))
	}
	_, _ = w.WriteString("</code></pre>\n")
	return ast.WalkContinue, nil
}
