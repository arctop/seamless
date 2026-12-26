package markdown

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"
)

// imageLoads lists what a browser would ask for as soon as it shows the
// fragment, with no click: every <img>, and every attribute that names
// something to load. An href on an <a> is not in it: that one waits for the
// owner's click. An empty list means that opening the item fetches nothing.
func imageLoads(t *testing.T, fragment string) []string {
	t.Helper()
	loading := map[string]bool{
		"src": true, "srcset": true, "poster": true, "background": true, "data": true,
		"style": true, "action": true, "formaction": true, "ping": true, "lowsrc": true,
		"dynsrc": true, "xlink:href": true, "manifest": true, "code": true, "codebase": true,
	}
	var out []string
	z := html.NewTokenizer(strings.NewReader(fragment))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return out
		case html.StartTagToken, html.SelfClosingTagToken:
			tok := z.Token()
			if tok.Data == "img" {
				out = append(out, "<img>")
			}
			for _, a := range tok.Attr {
				key := strings.ToLower(a.Key)
				switch {
				case loading[key] && a.Val != "":
					out = append(out, "<"+tok.Data+" "+key+"="+a.Val+">")
				case key == "href" && tok.Data != "a":
					out = append(out, "<"+tok.Data+" href="+a.Val+">")
				}
			}
		}
	}
}

// imageRenders is the body through both renderers, the two ways the console
// asks for one: Render for every peek, page and card, and RenderOutline for a
// note's own page. Both get a resolver, as the console always passes one.
func imageRenders(body string) map[string]string {
	outlined, _ := RenderOutline(body, testResolver)
	return map[string]string{
		"Render":        string(Render(body, testResolver)),
		"RenderOutline": string(outlined),
	}
}

// An image is a link to its address showing its alt text, in both renderers:
// the step's probe first, then each form an image takes.
func TestImage_IsALinkInBothRenderers(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"the probe", "![x](https://tracker.example/p.png)",
			`<p><a href="https://tracker.example/p.png">x</a></p>`},
		{"a protocol-relative address", "![x](//tracker.example/p.png)",
			`<p><a href="//tracker.example/p.png">x</a></p>`},
		{"plain http, with a title", `![x](http://tracker.example/p.png "a title")`,
			`<p><a href="http://tracker.example/p.png" title="a title">x</a></p>`},
		{"a query and a fragment", "![x](https://tracker.example/p.png?a=1&b=2#f)",
			`<p><a href="https://tracker.example/p.png?a=1&amp;b=2#f">x</a></p>`},
		{"no alt text", "![](https://tracker.example/p.png)",
			`<p><a href="https://tracker.example/p.png">image</a></p>`},
		{"reference style", "![x][ref]\n\n[ref]: https://tracker.example/p.png",
			`<p><a href="https://tracker.example/p.png">x</a></p>`},
		{"reference style, collapsed", "![x][]\n\n[x]: https://tracker.example/p.png",
			`<p><a href="https://tracker.example/p.png">x</a></p>`},
		{"reference style, shortcut", "![x]\n\n[x]: https://tracker.example/p.png",
			`<p><a href="https://tracker.example/p.png">x</a></p>`},
		{"alt text with markup is flattened", "![**bold** alt `code`](https://tracker.example/p.png)",
			`<p><a href="https://tracker.example/p.png">bold alt code</a></p>`},
		{"alt text is escaped", `![a & "c" > d](https://tracker.example/p.png)`,
			`<p><a href="https://tracker.example/p.png">a &amp; &#34;c&#34; &gt; d</a></p>`},
		{"alt text over two lines", "![a\nb](https://tracker.example/p.png)",
			`<p><a href="https://tracker.example/p.png">a b</a></p>`},
		{"alt text reads as a link's text would: entities and escapes taken",
			"![R&amp;D \\[draft\\] \\* &#35;1](https://tracker.example/p.png)",
			`<p><a href="https://tracker.example/p.png">R&amp;D [draft] * #1</a></p>`},
		{"a code span in the alt text stays as written", "![`a\\*b &amp;`](https://tracker.example/p.png)",
			`<p><a href="https://tracker.example/p.png">a\*b &amp;amp;</a></p>`},
		{"markup in a code span stays text", "![`<img src=x>`](https://tracker.example/p.png)",
			`<p><a href="https://tracker.example/p.png">&lt;img src=x&gt;</a></p>`},
		{"alt text of blanks alone", "![ ](https://tracker.example/p.png)",
			`<p><a href="https://tracker.example/p.png">image</a></p>`},
		{"alt text of raw html alone", "![<b></b>](https://tracker.example/p.png)",
			`<p><a href="https://tracker.example/p.png">image</a></p>`},
		{"a wiki link in the alt text is its name", "![see [[known]]](https://tracker.example/p.png)",
			`<p><a href="https://tracker.example/p.png">see known</a></p>`},
		{"a link in the alt text does not nest", "![a [b](https://example.com/b) c](https://tracker.example/p.png)",
			`<p><a href="https://tracker.example/p.png">a b c</a></p>`},
		{"an image in the alt text does not nest", "![a ![b](https://tracker.example/q.png) c](https://tracker.example/p.png)",
			`<p><a href="https://tracker.example/p.png">a b c</a></p>`},

		// Inside a link the image is its alt text, and the link keeps its own
		// destination: the image's address is not shown.
		{"inside a link", "[![x](https://tracker.example/p.png)](https://example.com/page)",
			`<p><a href="https://example.com/page">x</a></p>`},
		{"inside a link, no alt text", "[![](https://tracker.example/p.png)](https://example.com/page)",
			`<p><a href="https://example.com/page">image</a></p>`},
		{"inside a link, among words", "[a ![x](https://tracker.example/p.png) b](https://example.com/page)",
			`<p><a href="https://example.com/page">a x b</a></p>`},
		{"inside a reference-style link", "[![x](https://tracker.example/p.png)][page]\n\n[page]: https://example.com/page",
			`<p><a href="https://example.com/page">x</a></p>`},

		// The sanitizer decides which addresses a link may carry, as for any
		// link: a data: image and one of another scheme keep only their alt text.
		{"a data: image", "![x](data:image/png;base64,iVBORw0KGgo=)", `<p>x</p>`},
		{"a data: image of markup", "![x](data:image/svg+xml;base64,PHN2Zz4=)", `<p>x</p>`},
		{"another scheme", "![x](ftp://tracker.example/p.png)", `<p>x</p>`},
		{"a script address", "![x](javascript:alert(1))", `<p>x</p>`},

		// An address of this origin is a link too: the rule reads no address.
		{"a relative address", "![x](shots/p.png)", `<p><a href="shots/p.png">x</a></p>`},
		{"a path of this origin", "![x](/console/static/favicon.svg)",
			`<p><a href="/console/static/favicon.svg">x</a></p>`},

		// Raw HTML is off, so an <img> written as HTML never reaches the page.
		{"raw html, a block", `<img src="https://tracker.example/p.png">`, ``},
		{"raw html, inline", `text <img src="https://tracker.example/p.png" alt="x"> text`, `<p>text  text</p>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for renderer, got := range imageRenders(tc.body) {
				require.Equal(t, tc.want, strings.TrimSpace(got), renderer)
				require.Empty(t, imageLoads(t, got), renderer)
			}
		})
	}
}

// An image keeps its place: in a heading, a table cell, a list, a quote and
// inside emphasis it is a link there, and the outline reads its alt text.
func TestImage_IsALinkWhereverItStands(t *testing.T) {
	body := "## ![logo](https://tracker.example/l.png) Title\n\n" +
		"| a |\n|---|\n| ![cell](https://tracker.example/c.png) |\n\n" +
		"- [ ] ![item](//tracker.example/i.png)\n\n" +
		"> ![quote](http://tracker.example/q.png)\n\n" +
		"~~![gone](https://tracker.example/g.png)~~ **![strong](https://tracker.example/s.png)** see [[known]]\n"
	for renderer, got := range imageRenders(body) {
		for _, want := range []string{
			`<a href="https://tracker.example/l.png">logo</a> Title</h2>`,
			`<td><a href="https://tracker.example/c.png">cell</a></td>`,
			`<a href="//tracker.example/i.png">item</a></li>`,
			`<p><a href="http://tracker.example/q.png">quote</a></p>`,
			`<del><a href="https://tracker.example/g.png">gone</a></del>`,
			`<strong><a href="https://tracker.example/s.png">strong</a></strong>`,
			`href="/console/memories/ID123"`, // the wiki link beside them still resolves
		} {
			require.Contains(t, got, want, renderer)
		}
		require.Empty(t, imageLoads(t, got), renderer)
	}
	outlined, outline := RenderOutline(body, testResolver)
	require.Equal(t, []Heading{{Level: 2, Text: "logo Title", ID: "doc-logo-title"}}, outline)
	require.Contains(t, string(outlined), `<h2 id="doc-logo-title">`)
}

// No rendered body holds an image, and nothing in one loads without a click:
// every way of writing an address a browser would take for another origin's,
// and every element and attribute of raw HTML that loads something.
func TestImage_NothingLoadsWhenABodyIsShown(t *testing.T) {
	bodies := []string{
		// markdown images whose address a browser reads as another origin's
		"![x](HTTPS://tracker.example/p.png)",
		"![x](hTtP://tracker.example/p.png)",
		"![x](https:tracker.example/p.png)",
		"![x](https:/tracker.example/p.png)",
		"![x](///tracker.example/p.png)",
		"![x](\\\\tracker.example\\p.png)",
		"![x](/\\tracker.example/p.png)",
		"![x](\\/tracker.example/p.png)",
		"![x]( //tracker.example/p.png)",
		"![x](\t//tracker.example/p.png)",
		"![x](</\t/tracker.example/p.png>)",
		"![x](<//tracker.example/p a.png>)",
		"![x](<https://tracker.example/p a.png>)",
		"![x](https&#58;//tracker.example/p.png)",
		"![x](&#x2f;&#x2f;tracker.example/p.png)",
		"![x](&sol;&sol;tracker.example/p.png)",
		"![x](\\/\\/tracker.example/p.png)",
		"![x](/%2Ftracker.example/p.png)",
		"![x](%2F%2Ftracker.example/p.png)",
		"![x](//tracker.example:8443/p.png)",
		"![x](https://owner@tracker.example/p.png)",
		"![x](https://[2001:db8::1]/p.png)",
		"![x](http://192.0.2.7/p.png)",
		"![x](ws://tracker.example/p)",
		"![x](blob:https://tracker.example/1)",
		"![x](file:///etc/hosts)",
		"![x](data:image/gif;base64,R0lGODlhAQABAAAAACw=)",
		"![x](/console/events)",
		"![x](?next=//tracker.example/p.png)",
		"![x](#f)",
		"![x]()",
		"![x](https://tracker.example/p.png 'single')",
		"![x](https://tracker.example/p.png (paren))",
		"![](//tracker.example/p.png)",
		"![ ](//tracker.example/p.png)",
		"![x][R]\n\n[r]: //tracker.example/p.png",
		"![a](https://tracker.example/1.png)![b](https://tracker.example/2.png)",
		"![a ![b ![c](https://tracker.example/3.png)](https://tracker.example/2.png)](https://tracker.example/1.png)",
		"[![x](https://tracker.example/p.png)](//tracker.example/page)",
		"[![x](https://tracker.example/p.png)][gone]",
		"[[known|![x](https://tracker.example/p.png)]]",
		"# ![x](https://tracker.example/p.png)",
		"### ![x](https://tracker.example/p.png)\n\n## ![](https://tracker.example/p.png)",
		"Setext ![x](https://tracker.example/p.png)\n---",
		"1. ![x](https://tracker.example/p.png)\n   - ![y](https://tracker.example/q.png)",
		"| ![h](https://tracker.example/h.png) |\n|:-:|\n| ![c](https://tracker.example/c.png) |",
		"*![x](https://tracker.example/p.png)* `![code](https://tracker.example/p.png)`",
		"```\n![x](https://tracker.example/p.png)\n```",
		"    ![x](https://tracker.example/p.png)",
		"\\![x](https://tracker.example/p.png)",
		"!\n[x](https://tracker.example/p.png)",
		"<https://tracker.example/p.png> https://tracker.example/q.png www.tracker.example",

		// raw HTML that loads something
		`<img src="https://tracker.example/p.png">`,
		`<IMG SRC="https://tracker.example/p.png">`,
		`<img src=//tracker.example/p.png>`,
		`<img/src="https://tracker.example/p.png"/>`,
		"<img\nsrc=\"https://tracker.example/p.png\"\nalt=\"x\">",
		`text <img src="https://tracker.example/p.png" alt="x"> text`,
		`<img srcset="https://tracker.example/p.png 2x" alt="x">`,
		`<img src="/console/static/favicon.svg" lowsrc="https://tracker.example/p.png">`,
		`<picture><source srcset="https://tracker.example/p.png"><img src="https://tracker.example/q.png"></picture>`,
		`<video poster="https://tracker.example/p.png" src="https://tracker.example/v.mp4"></video>`,
		`<audio src="https://tracker.example/a.mp3" autoplay></audio>`,
		`<iframe src="https://tracker.example/"></iframe>`,
		`<embed src="https://tracker.example/p.png">`,
		`<object data="https://tracker.example/p.png"></object>`,
		`<input type="image" src="https://tracker.example/p.png">`,
		`<svg><image href="https://tracker.example/p.png"/></svg>`,
		`<svg><use xlink:href="https://tracker.example/p.svg#a"/></svg>`,
		`<link rel="stylesheet" href="https://tracker.example/x.css">`,
		`<link rel="prefetch" href="https://tracker.example/x">`,
		`<style>p{background:url(https://tracker.example/p.png)}</style>`,
		`<div style="background:url(https://tracker.example/p.png)">x</div>`,
		`<p style="background-image:url(//tracker.example/p.png)">x</p>`,
		`<table background="https://tracker.example/p.png"><tr><td>x</td></tr></table>`,
		`<body background="https://tracker.example/p.png">`,
		`<base href="https://tracker.example/">` + "\n\n![x](p.png)",
		`<meta http-equiv="refresh" content="0;url=https://tracker.example/">`,
		`<a href="https://example.com/" ping="https://tracker.example/ping">x</a>`,
		`<form action="https://tracker.example/"><button>go</button></form>`,
		`<script src="https://tracker.example/x.js"></script>`,
		`<!-- <img src="https://tracker.example/p.png"> -->`,
		`<![CDATA[<img src="https://tracker.example/p.png">]]>`,
		`<div><img src="https://tracker.example/p.png"></div>`,
		"<details>\n\n![x](https://tracker.example/p.png)\n\n</details>",
		`![x](https://tracker.example/p.png"><img src="https://tracker.example/q.png)`,
		`![x" src="https://tracker.example/q.png](https://tracker.example/p.png)`,
		`![x](https://tracker.example/p.png "t\"><img src=https://tracker.example/q.png>")`,
		`[x](https://example.com/"><img src="https://tracker.example/q.png">)`,
		`[[known|<img src="https://tracker.example/p.png">]]`,
	}
	for _, body := range bodies {
		for renderer, got := range imageRenders(body) {
			require.Empty(t, imageLoads(t, got), "%s of %q gave %q", renderer, body, got)
		}
	}
}

// The second layer, by itself: an <img> handed straight to either sanitizer
// leaves with no address, whatever its src was, so a renderer that wrote one
// (raw HTML switched on, a new extension) would still fetch nothing.
func TestImage_SanitizerLeavesNoSrc(t *testing.T) {
	cases := []struct{ raw, want string }{
		{`<img src="https://tracker.example/p.png" alt="x">`, `<img src="" alt="x">`},
		{`<img src="//tracker.example/p.png" alt="x">`, `<img src="" alt="x">`},
		{`<img src="/console/static/favicon.svg" alt="x">`, `<img src="" alt="x">`},
		{`<img src="p.png" alt="x">`, `<img src="" alt="x">`},
		{`<img src="data:image/png;base64,iVBORw0KGgo=" alt="x">`, `<img alt="x">`},
		{`<img srcset="https://tracker.example/p.png 2x" alt="x">`, `<img alt="x">`},
		{`<a href="https://example.com/"><img src="https://tracker.example/p.png" alt="x"></a>`,
			`<a href="https://example.com/"><img src="" alt="x"></a>`},
		{`<picture><source srcset="https://tracker.example/p.png"><img src="https://tracker.example/q.png" alt="q"></picture>`,
			`<img src="" alt="q">`},
		{`<video src="https://tracker.example/v.mp4" poster="https://tracker.example/p.png"></video>`, ``},
	}
	for _, tc := range cases {
		for name, p := range map[string]interface{ Sanitize(string) string }{"policy": policy, "outlinePolicy": outlinePolicy} {
			got := p.Sanitize(tc.raw)
			require.Equal(t, tc.want, got, "%s of %q", name, tc.raw)
			for _, load := range imageLoads(t, got) {
				require.Equal(t, "<img>", load, "%s of %q: an element may be left, an address may not", name, tc.raw)
			}
		}
	}
	// A link keeps its address: only src is emptied.
	require.Equal(t, `<a href="https://example.com/">x</a>`, policy.Sanitize(`<a href="https://example.com/">x</a>`))
}
