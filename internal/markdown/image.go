package markdown

import (
	stdhtml "html"
	"net/url"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
)

// Text an agent wrote draws no image. A browser fetches an <img> as soon as
// the item is opened, from whatever address the text names, so an image is
// rendered as a link in its place: the address is asked only when the owner
// clicks it. The rule reads no address. Every image is a link, whatever its
// destination: the console serves no picture an agent's text could name, so
// there is no image of this origin to keep, and no rule about which addresses
// are remote to get wrong.
//
// Two layers hold it, as for the rest of the package. imageRenderer is on the
// one engine both renderers share (md), so Render and RenderOutline never
// write an <img>. newPolicy (render.go) is the sanitizer both run, and noSrc
// in it empties any src that reaches it, so an <img> from anywhere else (raw
// HTML, were it ever switched on) would name no address either.

// imageLabel is what the link shows for an image with no alt text.
const imageLabel = "image"

// imageRenderer writes an image as a link to its destination showing its alt
// text, in place of goldmark's <img>.
type imageRenderer struct{}

func (imageRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindImage, renderImage)
}

// renderImage writes <a href="destination" title="title">alt text</a>, as
// goldmark writes a link; whether the address may stand in an href is the
// sanitizer's call, as for every link (a data: or other-scheme address loses
// it and the alt text stays). An image inside a link is its alt text alone:
// the link around it keeps its own destination, and the image's is dropped.
func renderImage(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.Image)
	linked := !insideLink(n)
	if linked {
		_, _ = w.WriteString(`<a href="`)
		if !html.IsDangerousURL(n.Destination) {
			_, _ = w.WriteString(string(util.EscapeHTML(util.URLEscape(n.Destination, true))))
		}
		_, _ = w.WriteString(`"`)
		if n.Title != nil {
			_, _ = w.WriteString(` title="`)
			html.DefaultWriter.Write(w, n.Title)
			_, _ = w.WriteString(`"`)
		}
		_, _ = w.WriteString(`>`)
	}
	if strings.TrimSpace(inlineText(n, source)) == "" {
		_, _ = w.WriteString(imageLabel)
	} else {
		writeAlt(w, n, source)
	}
	if linked {
		_, _ = w.WriteString(`</a>`)
	}
	return ast.WalkSkipChildren, nil
}

// writeAlt writes the alt text of n: what its inline content reads as, with
// the markup dropped, as it is for an alt attribute, so a link or an image
// inside it never nests. Text is written as goldmark writes it anywhere
// (entities resolved, backslash escapes taken, the rest escaped), and a code
// span's as it stands.
func writeAlt(w util.BufWriter, n ast.Node, source []byte) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch t := c.(type) {
		case *ast.Text:
			if t.IsRaw() {
				html.DefaultWriter.RawWrite(w, t.Value(source))
			} else {
				html.DefaultWriter.Write(w, t.Value(source))
			}
			if t.SoftLineBreak() || t.HardLineBreak() {
				_, _ = w.WriteString(" ")
			}
		case *ast.String:
			html.DefaultWriter.RawWrite(w, t.Value)
		case *wikiLink:
			_, _ = w.WriteString(stdhtml.EscapeString(t.display))
		default:
			writeAlt(w, c, source)
		}
	}
}

// insideLink reports whether n sits in a link's text.
func insideLink(n ast.Node) bool {
	for p := n.Parent(); p != nil; p = p.Parent() {
		if _, ok := p.(*ast.Link); ok {
			return true
		}
	}
	return false
}

// noSrc is the sanitizer's rewrite of every src (newPolicy): it leaves
// nothing of the address. The UGC policy allows <img>, and bluemonday cannot
// take an element back out, so an element that reaches the sanitizer with a
// src leaves with src="", which no browser fetches.
func noSrc(u *url.URL) { *u = url.URL{} }
