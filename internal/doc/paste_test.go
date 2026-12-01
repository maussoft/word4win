package doc

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
)

// clipboardHTML wraps a fragment as browsers put it on the clipboard of
// Windows, copied from a page at source.
func clipboardHTML(source, fragment string) []byte {
	const head = "Version:0.9\r\nStartHTML:%010d\r\nEndHTML:%010d\r\nStartFragment:%010d\r\nEndFragment:%010d\r\nSourceURL:%s\r\n"
	before, after := "<html><body>\r\n<!--StartFragment-->", "<!--EndFragment-->\r\n</body>\r\n</html>"
	n := len(fmt.Sprintf(head, 0, 0, 0, 0, source))
	from := n + len(before)
	to := from + len(fragment)
	return []byte(fmt.Sprintf(head, n, to+len(after), from, to, source) + before + fragment + after + "\x00")
}

func paste(t *testing.T, fragment string, opt PasteOptions) *Document {
	t.Helper()
	d := ReadClipboardHTML(clipboardHTML("https://example.com/docs/page.html", fragment), opt)
	if d == nil {
		t.Fatalf("nothing read of %s", fragment)
	}
	return d
}

func para(t *testing.T, d *Document, i int) *Paragraph {
	t.Helper()
	if i >= len(d.Blocks) {
		t.Fatalf("no block %d of %d", i, len(d.Blocks))
	}
	p, ok := d.Blocks[i].(*Paragraph)
	if !ok {
		t.Fatalf("block %d is no paragraph", i)
	}
	return p
}

// A selection in a paragraph, as Chrome copies it: spans with the style
// of the page on them. That style is not kept: the text is Normal.
func TestPasteChromeInline(t *testing.T) {
	page := `color: rgb(32, 33, 34); font-family: Georgia, serif; font-size: 14px; background-color: rgb(255, 255, 255);`
	d := paste(t, `<span style="`+page+` font-weight: 400; white-space: normal; display: inline !important; float: none;">The quick </span><b style="`+page+`">brown</b><span style="`+page+`"> fox <a href="/wiki/Fox" style="color: rgb(51, 102, 204); text-decoration: underline;">jumps</a><sup style="line-height: 1; font-size: 11.2px;">[1]</sup> <span style="color: #c00000; font-size: 28px">red</span></span><br class="Apple-interchange-newline">`,
		PasteOptions{})
	if len(d.Blocks) != 1 {
		t.Fatalf("%d blocks", len(d.Blocks))
	}
	p := para(t, d, 0)
	if p.Text() != "The quick brown fox jumps[1] red" {
		t.Errorf("text %q", p.Text())
	}
	if r := p.Runs[0]; r.Font != "" || r.Size != 0 || r.Color != nil || r.Highlight != nil {
		t.Errorf("first run %+v", r)
	}
	if !p.Runs[1].Bold || p.Runs[2].Bold {
		t.Errorf("bold: %+v", p.Runs)
	}
	// A link looks like the links of the editor.
	if link := p.Runs[3]; link.Link != "https://example.com/wiki/Fox" || link.Underline || link.Color != nil {
		t.Errorf("link %+v", link)
	}
	if sup := p.Runs[4]; !sup.Super || sup.Size != 0 {
		t.Errorf("superscript %+v", sup)
	}
	// What differs from the text of the page stays: 28px in text of 14px
	// is twice the default size.
	if red := p.Runs[len(p.Runs)-1]; red.Color == nil || *red.Color != (Color{0xC0, 0, 0}) || red.Size != 2*DefaultSize {
		t.Errorf("red %+v", red)
	}
	// One line of text joins the paragraph it is pasted in, in its font.
	rtf := string(WriteRTFFragment(d, "Verdana", 14))
	if strings.Contains(rtf, `\par`) || !strings.Contains(rtf, "Verdana") || !strings.Contains(rtf, `\fs28 The quick`) {
		t.Errorf("rtf %s", rtf)
	}
}

// Whole blocks, as Chrome copies them from a page like GitHub.
func TestPasteChromeBlocks(t *testing.T) {
	fonts := func(f string) string {
		if f == "Segoe UI" || f == "Consolas" {
			return f
		}
		return ""
	}
	d := paste(t, `<h2 style="margin-top: 24px; margin-bottom: 16px; font-size: 1.5em; font-weight: 600; font-family: -apple-system, BlinkMacSystemFont, &quot;Segoe UI&quot;, Helvetica, sans-serif;">Features</h2>`+
		`<p style="margin-top: 0px; margin-bottom: 16px; font-size: 16px;">Some <strong style="font-weight: 600;">bold</strong>, <em>italic</em>, <u>under</u>, <s>gone</s>, <code style="font-family: ui-monospace, SFMono-Regular, Consolas, monospace; font-size: 85%; background-color: rgba(129, 139, 152, 0.12);">code</code>, <span style="font-size: 1.5em">large</span> and <small>small</small>.</p>`+
		`<ul style="font-size: 16px;"><li>one</li><li>two<ol><li>nested</li></ol></li></ul>`+
		`<table><thead><tr><th>Name</th><th>Value</th></tr></thead><tbody><tr><th>a</th><td style="text-align: right; color: red; background-color: #eee">1</td></tr></tbody></table>`+
		`<div>line one</div><div>line two</div><div><br></div><p>End.</p>`,
		PasteOptions{FontName: fonts})

	// A heading and a paragraph are those of the styles: not the font of
	// the page, nor its margins.
	h := para(t, d, 0)
	if h.Heading != 2 || h.Runs[0].Size != 0 || h.Runs[0].Bold || h.Runs[0].Font != "" || h.SpaceAfter != 0 {
		t.Errorf("heading %+v %+v", h, h.Runs[0])
	}
	p := para(t, d, 1)
	if p.SpaceAfter != paraSpace || p.Text() != "Some bold, italic, under, gone, code, large and small." {
		t.Errorf("paragraph %v %q", p.SpaceAfter, p.Text())
	}
	style := map[string]Run{}
	for _, r := range p.Runs {
		style[strings.Trim(r.Text, " ,.")] = r
	}
	if !style["bold"].Bold || !style["italic"].Italic || !style["under"].Underline || !style["gone"].Strike {
		t.Errorf("styles %+v", p.Runs)
	}
	if c := style["code"]; c.Font != CodeFont || c.Size != CodeSize || c.Highlight == nil {
		t.Errorf("code %+v", c)
	}
	// The 16px of the page is the default size, other sizes go along.
	if style["large"].Size != 16.5 || style["small"].Size != 9 || style["Some"].Size != 0 {
		t.Errorf("sizes %+v", p.Runs)
	}
	one, two, nested := para(t, d, 2), para(t, d, 3), para(t, d, 4)
	if one.List == nil || one.List.Ordered || two.List == nil || nested.List == nil || !nested.List.Ordered || nested.List.Level != 1 {
		t.Errorf("lists %+v %+v %+v", one.List, two.List, nested.List)
	}
	table, ok := d.Blocks[5].(*Table)
	if !ok || !table.Header || len(table.Rows) != 2 {
		t.Fatalf("table %+v", d.Blocks[5])
	}
	head := table.Rows[1].Cells[0].Blocks[0].(*Paragraph)
	cell := table.Rows[1].Cells[1].Blocks[0].(*Paragraph)
	if !head.Runs[0].Bold || cell.Align != AlignRight || cell.Runs[0].Color == nil || cell.Runs[0].Highlight != nil {
		t.Errorf("cells %+v %+v", head.Runs[0], cell.Runs[0])
	}
	// The lines of <div>s have no space between them, an empty one is a
	// blank line.
	if l := para(t, d, 6); l.Text() != "line one" || l.SpaceAfter != 0 {
		t.Errorf("div %q %v", l.Text(), l.SpaceAfter)
	}
	if l := para(t, d, 8); len(l.Runs) != 0 {
		t.Errorf("blank line %+v", l.Runs)
	}
	if l := para(t, d, 9); l.Text() != "End." || l.SpaceAfter != paraSpace {
		t.Errorf("last %q %v", l.Text(), l.SpaceAfter)
	}
	// Every block is a paragraph, but the text at the end runs on. The
	// paragraphs are Normal: not in the font at the caret.
	rtf := string(WriteRTFFragment(d, "Arial", 14))
	if !strings.HasSuffix(strings.TrimSpace(rtf), "End.}}") || !strings.Contains(rtf, `\fs22 line one}\par`) || strings.Contains(rtf, "Arial") {
		t.Errorf("rtf %s", rtf)
	}
}

// Firefox copies a part of a list as items without the list.
func TestPasteFirefoxItems(t *testing.T) {
	d := paste(t, `<li>the end of <i>one</i></li><li>two</li>`, PasteOptions{})
	if len(d.Blocks) != 2 {
		t.Fatalf("%d blocks", len(d.Blocks))
	}
	one, two := para(t, d, 0), para(t, d, 1)
	if one.List == nil || two.List == nil || one.Text() != "the end of one" || two.Text() != "two" || !one.Runs[1].Italic {
		t.Errorf("items %+v %+v", one, two)
	}
	// A list item stays a paragraph of its own.
	if rtf := string(WriteRTFFragment(d, "", 0)); !strings.HasSuffix(strings.TrimSpace(rtf), `two}\par`+"\r\n}") {
		t.Errorf("rtf %s", rtf)
	}
}

// Google Docs wraps all it copies in a <b> that is not bold.
func TestPasteGoogleDocs(t *testing.T) {
	d := paste(t, `<meta charset='utf-8'><b style="font-weight:normal;" id="docs-internal-guid-1"><p dir="ltr" style="line-height:1.38;margin-top:0pt;margin-bottom:0pt;">`+
		`<span style="font-size:11pt;font-family:Arial,sans-serif;color:#000000;background-color:transparent;font-weight:400;text-decoration:none;vertical-align:baseline;white-space:pre-wrap;">Plain  and </span>`+
		`<span style="font-size:11pt;font-family:Arial,sans-serif;color:#000000;background-color:#ffff00;font-weight:700;font-style:italic;text-decoration:underline;vertical-align:baseline;white-space:pre-wrap;">marked</span>`+
		`<span style="font-size:11pt;font-family:Arial,sans-serif;color:#000000;white-space:pre-wrap;"><span style="font-size:0.6em;vertical-align:super;">2</span></span></p>`+
		`<ul><li dir="ltr" style="list-style-type:disc;"><p dir="ltr" role="presentation"><span style="font-size:11pt;font-family:Arial,sans-serif;color:#000000;">Item</span></p></li><ul><li><p><span style="font-size:11pt;font-family:Arial,sans-serif;color:#000000;">Nested</span></p></li></ul></ul></b>`,
		PasteOptions{})
	p := para(t, d, 0)
	if p.Text() != "Plain  and marked2" || p.SpaceAfter != 0 {
		t.Errorf("paragraph %q %v", p.Text(), p.SpaceAfter)
	}
	// The Arial 11 in black of the document is Normal here.
	if r := p.Runs[0]; r.Bold || r.Font != "" || r.Size != 0 || r.Color != nil || r.Highlight != nil {
		t.Errorf("plain %+v", r)
	}
	if r := p.Runs[1]; !r.Bold || !r.Italic || !r.Underline || r.Highlight == nil || *r.Highlight != (Color{255, 255, 0}) {
		t.Errorf("marked %+v", r)
	}
	if r := p.Runs[2]; !r.Super || r.Size != 0 {
		t.Errorf("superscript %+v", r)
	}
	if item, nested := para(t, d, 1), para(t, d, 2); item.List == nil || nested.List == nil || nested.List.Level != 1 || nested.Text() != "Nested" {
		t.Errorf("list %+v %+v", item, nested)
	}
}

// Code: the lines of an editor (VS Code) and the <pre> of a web page are
// the Code style and keep their spaces. The colours of highlighted code
// stay, but not those of a dark editor.
func TestPasteCode(t *testing.T) {
	d := paste(t, `<div style="color: #cccccc;background-color: #1f1f1f;font-family: Consolas, 'Courier New', monospace;font-size: 14px;white-space: pre;">`+
		`<div><span style="color: #c586c0;">if</span><span style="color: #cccccc;"> x {</span></div><div><span style="color: #cccccc;">    </span><span style="color: #c586c0;">return</span></div><br><div><span style="color: #cccccc;">}</span></div></div>`,
		PasteOptions{})
	if len(d.Blocks) != 4 {
		t.Fatalf("%d blocks", len(d.Blocks))
	}
	if l := para(t, d, 1); l.Text() != "    return" || l.SpaceAfter != 0 || !l.Code {
		t.Errorf("line %q %v", l.Text(), l.SpaceAfter)
	}
	if r := para(t, d, 0).Runs[0]; r.Font != "" || r.Size != 0 || r.Color != nil || r.Highlight != nil {
		t.Errorf("run %+v", r)
	}
	// The empty line is a line of the code, the last line ends it.
	if l := para(t, d, 2); len(l.Runs) != 0 || !l.Code {
		t.Errorf("blank line %+v", l)
	}
	if l := para(t, d, 3); !l.Code || l.SpaceAfter != paraSpace {
		t.Errorf("last line %+v", l)
	}

	d = paste(t, `<pre style="background-color: rgb(246, 248, 250); font-family: ui-monospace, monospace; font-size: 13.6px;"><code><span style="color: rgb(207, 34, 46);">import</span> os

	<b>print</b>(1)
</code></pre>`, PasteOptions{})
	if len(d.Blocks) != 3 {
		t.Fatalf("%d lines", len(d.Blocks))
	}
	first, last := para(t, d, 0), para(t, d, 2)
	if !first.Code || first.Text() != "import os" || last.Text() != "\tprint(1)" || !last.Runs[1].Bold {
		t.Errorf("lines %+v %+v", first, last)
	}
	if r := first.Runs[0]; r.Color == nil || *r.Color != (Color{207, 34, 46}) || r.Font != "" || r.Size != 0 || r.Highlight != nil {
		t.Errorf("run %+v", r)
	}
}

// The text of a dark page is light: it is not pasted white on white.
func TestPasteLegible(t *testing.T) {
	d := paste(t, `<p style="color: rgb(230, 237, 243)">light <span style="color: #c00">red</span> <span style="background: #222">on dark</span></p>`, PasteOptions{})
	p := para(t, d, 0)
	if p.Runs[0].Color != nil || p.Runs[1].Color == nil {
		t.Errorf("colours %+v", p.Runs)
	}
	if r := p.Runs[len(p.Runs)-1]; r.Color == nil || r.Highlight == nil {
		t.Errorf("light on dark %+v", r)
	}
}

func TestPastePictures(t *testing.T) {
	png, err := os.ReadFile("testdata/writer/picture.png") // 96 x 64
	if err != nil {
		t.Fatal(err)
	}
	var fetched []string
	var mu sync.Mutex
	fetch := func(u string) ([]byte, error) { // called for several pictures at a time
		mu.Lock()
		fetched = append(fetched, u)
		mu.Unlock()
		if strings.HasSuffix(u, "missing.png") {
			return nil, errors.New("not found")
		}
		return png, nil
	}
	fragment := `<p>A <img src="img/a.png" alt="first"> and <a href="https://example.org/"><img src="https://cdn.example.net/b.png" width="48"></a>, ` +
		`<img src="img/a.png" style="width: 24pt"> <img src="missing.png" alt="gone"> <img src="file:///C:/Users/me/secret.png"> <img src="//host/share/c.png"></p>`
	d := paste(t, fragment, PasteOptions{Fetch: fetch, MaxWidth: 60})
	var pictures []Run
	for _, r := range para(t, d, 0).Runs {
		if r.Image != nil {
			pictures = append(pictures, r)
		}
	}
	if len(pictures) != 4 {
		t.Fatalf("%d pictures of %v", len(pictures), fetched)
	}
	// No wider than the page, with the size of the HTML, and as a link.
	if a := pictures[0].Image; a.Width != 60 || a.Height != 40 || a.Alt != "first" {
		t.Errorf("first %v x %v %q", a.Width, a.Height, a.Alt)
	}
	if b := pictures[1]; b.Image.Width != 36 || b.Image.Height != 24 || b.Link != "https://example.org/" {
		t.Errorf("second %v x %v %q", b.Image.Width, b.Image.Height, b.Link)
	}
	if c := pictures[2].Image; c.Width != 24 || c.Height != 16 {
		t.Errorf("third %v x %v", c.Width, c.Height)
	}
	if text := para(t, d, 0).Text(); !strings.Contains(text, "gone") {
		t.Errorf("no alternative text in %q", text)
	}
	// Every picture is fetched once; a page of the web gets no files.
	want := map[string]bool{"https://example.com/docs/img/a.png": true, "https://cdn.example.net/b.png": true,
		"https://example.com/docs/missing.png": true, "https://host/share/c.png": true}
	if len(fetched) != len(want) {
		t.Errorf("fetched %v", fetched)
	}
	for _, u := range fetched {
		if !want[u] {
			t.Errorf("fetched %s", u)
		}
	}

	// A page that is a file can have pictures in files, on this computer.
	fetched = nil
	data := clipboardHTML("file:///C:/Users/me/page.html", `<img src="pictures/a.png"><img src="file://server/share/b.png"><img src="https://example.com/c.png">`)
	if ReadClipboardHTML(data, PasteOptions{Fetch: fetch}) == nil {
		t.Fatal("nothing read")
	}
	if len(fetched) != 2 || fetched[0] == "file://server/share/b.png" || fetched[1] == "file://server/share/b.png" {
		t.Errorf("fetched %v", fetched)
	}
	if !ClipboardHTMLIsPicture(data) || ClipboardHTMLIsPicture(clipboardHTML("", fragment)) {
		t.Error("a picture without text is not told from text with pictures")
	}
	// What is on the web is known before it is fetched, to ask first.
	if web := ClipboardHTMLPictures(data); len(web) != 1 || web[0] != "https://example.com/c.png" {
		t.Errorf("pictures on the web: %v", web)
	}
	if web := ClipboardHTMLPictures(clipboardHTML("https://example.com/docs/page.html", fragment)); len(web) != 4 {
		t.Errorf("pictures on the web: %v", web)
	}
	if web := ClipboardHTMLPictures(clipboardHTML("", `<p>text <img src="data:image/png;base64,AAAA"></p>`)); len(web) != 0 {
		t.Errorf("pictures on the web: %v", web)
	}

	// Without Fetch only the pictures in the HTML itself.
	d = ReadClipboardHTML(clipboardHTML("", `<img src="https://example.com/c.png" alt="c">`), PasteOptions{})
	if d == nil || para(t, d, 0).Text() != "c" {
		t.Errorf("picture without Fetch: %+v", d)
	}
}

// The fragment is told by comments or by offsets, and what is around it
// tells what it is part of.
func TestClipboardFragment(t *testing.T) {
	// Marks in a list: the items are numbered.
	page := "Version:1.0\r\nStartHTML:0000000000\r\nEndHTML:0000000000\r\nStartFragment:0000000000\r\nEndFragment:0000000000\r\n" +
		`<html><head><title>no</title></head><body><p>before</p><ol><li>no</li><!--StartFragment--><li>yes</li><li>also</li><!--EndFragment--><li>no</li></ol><p>after</p></body></html>`
	d := ReadClipboardHTML([]byte(page), PasteOptions{})
	if d == nil || len(d.Blocks) != 2 || d.PlainText() != "yes\nalso\n" || !para(t, d, 0).List.Ordered {
		t.Errorf("fragment in a list: %+v", d)
	}

	// No marks: the offsets.
	head := "Version:0.9\r\nStartHTML:%08d\r\nEndHTML:%08d\r\nStartFragment:%08d\r\nEndFragment:%08d\r\n"
	n := len(fmt.Sprintf(head, 0, 0, 0, 0))
	before, fragment, after := "<html><body><b>bold café ", "<i>copied</i> text", " not this</b></body></html>"
	page = fmt.Sprintf(head, n, n+len(before+fragment+after), n+len(before), n+len(before+fragment)) + before + fragment + after
	d = ReadClipboardHTML([]byte(page), PasteOptions{})
	if d == nil || d.PlainText() != "copied text\n" {
		t.Fatalf("fragment by offsets: %+v", d)
	}
	if r := para(t, d, 0).Runs; !r[0].Bold || !r[0].Italic || !r[1].Bold || r[1].Italic {
		t.Errorf("runs %+v", r)
	}

	// Rows without their table.
	d = paste(t, `<tr><td>a</td><td>b</td></tr><tr><td>c</td><td>d</td></tr>`, PasteOptions{})
	if table, ok := d.Blocks[0].(*Table); !ok || len(table.Rows) != 2 || len(table.Rows[1].Cells) != 2 {
		t.Errorf("rows: %+v", d.Blocks[0])
	}

	// Only HTML, and nothing at all.
	if d = ReadClipboardHTML([]byte("<p>just <b>HTML</b></p>"), PasteOptions{}); d == nil || d.PlainText() != "just HTML\n" {
		t.Errorf("plain HTML: %+v", d)
	}
	if d = ReadClipboardHTML(clipboardHTML("", " <span> </span>\n"), PasteOptions{}); d != nil {
		t.Errorf("nothing is something: %+v", d.Blocks)
	}
}

// What ReadHTML does for files too.
func TestHTMLBrowserRules(t *testing.T) {
	d := ReadHTML([]byte(`<p>text<br></p><p><br></p><p>a<br> b</p><li>one</li><li>two</li>`+
		`<p><b style="font-weight: normal">plain</b> <u>under <span style="text-decoration: none">still</span></u> <span style="text-transform: uppercase">caps</span>`+
		` <span style="color: hsl(120, 100%, 25%)">green</span> <span style="background: rebeccapurple; color: rgba(0, 0, 0, 0.5)">x</span></p>`+
		`<p style="white-space: pre-wrap">  two  spaces</p>`), "")
	if len(d.Blocks) != 7 {
		t.Fatalf("%d blocks: %q", len(d.Blocks), d.PlainText())
	}
	if d.PlainText() != "text\n\na\nb\none\ntwo\nplain under still CAPS green x\n  two  spaces\n" {
		t.Errorf("text %q", d.PlainText())
	}
	// A task list, and what WriteHTML writes of a paragraph.
	d2 := ReadHTML([]byte(`<ul><li><input type="checkbox" checked> done</li><li><input type="checkbox"> open</li></ul>`+
		`<p style="text-indent: 18pt; line-height: 1.7">indented</p>`), "")
	if d2.PlainText() != "☑ done\n☐ open\nindented\n" {
		t.Errorf("task list %q", d2.PlainText())
	}
	if p := para(t, d2, 2); p.FirstIndent != 18 || p.LineSpacing != 1.5 {
		t.Errorf("paragraph %+v", p)
	}
	if one := para(t, d, 3); one.List == nil || one.List.Ordered {
		t.Errorf("item %+v", one)
	}
	style := map[string]Run{}
	for _, r := range para(t, d, 5).Runs {
		style[strings.TrimSpace(r.Text)] = r
	}
	if _, ok := style["plain"]; !ok || style["plain"].Bold || !style["under still"].Underline {
		t.Errorf("styles %+v", style)
	}
	if c := style["green"].Color; c == nil || *c != (Color{0, 128, 0}) {
		t.Errorf("hsl %+v", c)
	}
	if x := style["x"]; x.Color == nil || *x.Color != (Color{128, 128, 128}) || x.Highlight == nil || *x.Highlight != (Color{0x66, 0x33, 0x99}) {
		t.Errorf("colours %+v %+v", x.Color, x.Highlight)
	}
}

// The layout of paragraphs: indents stay, the space between paragraphs
// is that of the styles.
func TestPasteParagraphs(t *testing.T) {
	png, err := os.ReadFile("testdata/writer/picture.png") // 96 x 64
	if err != nil {
		t.Fatal(err)
	}
	d := paste(t, `<p style="text-indent: 2em; line-height: 2; margin: 24px 0 0">first</p><p style="margin-top: 24px; margin-bottom: 8px; line-height: 1.2">second</p>`+
		`<p style="margin-top: 24px">third</p><address>address</address><blockquote>quote<blockquote>in a quote</blockquote></blockquote>`+
		`<p style="text-indent: -9999px"><img src="data:image/png;base64,`+base64.StdEncoding.EncodeToString(png)+`" height="32"></p>`, PasteOptions{})
	first, second, third := para(t, d, 0), para(t, d, 1), para(t, d, 2)
	// No margin under the first, but one above the second: a space.
	if first.FirstIndent != 22 || first.LineSpacing != 0 || first.SpaceBefore != 0 || first.SpaceAfter != paraSpace {
		t.Errorf("first %+v", first)
	}
	if second.SpaceBefore != 0 || second.SpaceAfter != paraSpace || second.FirstIndent != 0 {
		t.Errorf("second %+v", second)
	}
	if third.SpaceBefore != 0 || third.SpaceAfter != paraSpace {
		t.Errorf("third %+v", third)
	}
	if a := para(t, d, 3); !a.Runs[0].Italic {
		t.Errorf("address %+v", a.Runs[0])
	}
	if q, in := para(t, d, 4), para(t, d, 5); !q.Quote || q.LeftIndent != 0 || !in.Quote || in.LeftIndent != listStep {
		t.Errorf("quotes %v %v", q.LeftIndent, in.LeftIndent)
	}
	if p := para(t, d, 6); p.FirstIndent != 0 || p.Runs[0].Image == nil || p.Runs[0].Image.Width != 36 || p.Runs[0].Image.Height != 24 {
		t.Errorf("picture %+v", p)
	}
}

func TestPasteTable(t *testing.T) {
	d := paste(t, `<table><caption>The caption</caption><tr><td rowspan="2">a</td><td>b</td></tr><tr><td>a much longer cell of text</td></tr></table>`,
		PasteOptions{MaxWidth: 400})
	if c := para(t, d, 0); c.Text() != "The caption" || c.Align != AlignCenter {
		t.Errorf("caption %+v", c)
	}
	table, ok := d.Blocks[1].(*Table)
	if !ok || len(table.Rows) != 2 || len(table.Rows[1].Cells) != 2 {
		t.Fatalf("table %+v", d.Blocks[1])
	}
	// The cell over two rows keeps the cell under it in its column.
	if cellText(table.Rows[1].Cells[0].Blocks) != "" || cellText(table.Rows[1].Cells[1].Blocks) != "a much longer cell of text" {
		t.Errorf("second row %+v", table.Rows[1])
	}
	// The columns are as wide as their text, not half the page each.
	if w := table.ColWidths; len(w) != 2 || w[0] >= w[1] || w[1] > 200 {
		t.Errorf("widths %v", w)
	}
	// A table that is too wide fills the page.
	long := strings.Repeat("many words in a cell ", 20)
	d = paste(t, `<table><tr><td>short</td><td>`+long+`</td><td>`+long+`</td></tr></table>`, PasteOptions{MaxWidth: 400})
	w := d.Blocks[0].(*Table).ColWidths
	if len(w) != 3 || w[0]+w[1]+w[2] < 399 || w[0]+w[1]+w[2] > 401 || w[0] > 60 || w[1] != w[2] {
		t.Errorf("widths %v", w)
	}
}

// Paragraphs get the styles of the editor by their look, where the HTML
// does not say what they are.
func TestPasteStyles(t *testing.T) {
	page := `font-family: Verdana; font-size: 16px; color: rgb(51, 51, 51); background-color: rgb(250, 250, 250);`
	d := paste(t, `<div style="`+page+` font-size: 32px; font-weight: 700">A title</div>`+
		`<div style="`+page+` margin-bottom: 20px">Text of the page with <span style="color: rgb(136, 136, 136)">grey</span> and <b>bold</b> words in it.</div>`+
		`<div style="`+page+` font-size: 21px; font-weight: 700">A smaller title</div>`+
		`<div style="`+page+`"><span style="font-family: 'Courier New', monospace">a line of code</span></div>`+
		`<blockquote style="`+page+` color: rgb(101, 109, 118); font-style: italic">A quote</blockquote>`+
		`<h3 style="font-family: Georgia; color: rgb(0, 80, 160)">A real <i>heading</i></h3>`,
		PasteOptions{})
	title, text, small := para(t, d, 0), para(t, d, 1), para(t, d, 2)
	if title.Heading != 1 || small.Heading != 3 || title.Runs[0].Bold || title.Runs[0].Size != 0 || title.Runs[0].Font != "" {
		t.Errorf("titles %+v %+v", title, small)
	}
	if text.Heading != 0 || text.SpaceAfter != paraSpace {
		t.Errorf("text %+v", text)
	}
	for _, r := range text.Runs {
		if r.Font != "" || r.Size != 0 || r.Highlight != nil || (r.Color != nil) != (r.Text == "grey") {
			t.Errorf("run %+v", r)
		}
	}
	if code := para(t, d, 3); !code.Code || code.Runs[0].Font != "" {
		t.Errorf("code %+v", code)
	}
	if quote := para(t, d, 4); !quote.Quote || quote.Runs[0].Color != nil || !quote.Runs[0].Italic {
		t.Errorf("quote %+v", quote.Runs[0])
	}
	if h := para(t, d, 5); h.Heading != 3 || h.Runs[0].Font != "" || h.Runs[0].Color != nil || !h.Runs[1].Italic {
		t.Errorf("heading %+v", h.Runs)
	}
}
