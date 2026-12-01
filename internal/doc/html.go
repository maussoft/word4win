package doc

import (
	"bytes"
	"fmt"
	"html"
	"math"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// ---- reading ----

// ReadHTML converts an HTML page to a document: headings, paragraphs,
// lists, quotes, preformatted text, tables, links, pictures (local files
// relative to baseDir and data: URLs) and the common inline formatting,
// including the colours, fonts and sizes of style attributes.
func ReadHTML(src []byte, baseDir string) *Document {
	root, err := xhtml.Parse(bytes.NewReader(src))
	d := &Document{}
	if err != nil {
		return FromPlainText(string(src))
	}
	h := &htmlReader{doc: d, base: baseDir}
	body := findElement(root, atom.Body)
	if body == nil {
		body = root
	}
	h.block(body, htmlCtx{after: paraSpace})
	h.flush()
	if len(d.Blocks) == 0 {
		d.Blocks = []Block{&Paragraph{}}
	}
	d.Normalize()
	return d
}

func findElement(n *xhtml.Node, a atom.Atom) *xhtml.Node {
	if n.Type == xhtml.ElementNode && n.DataAtom == a {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := findElement(c, a); f != nil {
			return f
		}
	}
	return nil
}

type htmlCtx struct {
	out     *[]Block // nil: the document
	quote   bool
	pre     bool
	keep    bool   // white-space: pre, the spaces and line ends of the text count
	caps    string // text-transform
	align   Align
	heading int
	list    *List   // the list of the item being read
	indent  float64 // margin-left of the paragraphs, in points
	first   float64 // text-indent: the indent of their first line
	before  float64 // the space before the paragraphs
	after   float64 // the space after the paragraphs
	line    float64 // their line spacing
	inItem  bool
	level   int // list nesting, when inList
	inList  bool
	run     Run // the inline style
}

type htmlReader struct {
	doc       *Document
	base      string
	cur       *Paragraph
	curOut    *[]Block
	curKeep   bool // the current paragraph keeps its spaces
	first     bool // the next paragraph is the first of a list item
	itemList  *List
	itemStart int

	// For the HTML of the clipboard, see ReadClipboardHTML.
	paste  bool
	opt    PasteOptions
	source *url.URL          // the page it was copied from
	images map[string]*Image // the downloaded pictures, by URL
}

func (h *htmlReader) add(out *[]Block, b Block) {
	if out != nil {
		*out = append(*out, b)
		return
	}
	h.doc.Blocks = append(h.doc.Blocks, b)
}

// para returns the paragraph that inline content goes into, starting one
// when needed.
func (h *htmlReader) para(ctx htmlCtx) *Paragraph {
	if h.cur != nil {
		return h.cur
	}
	p := &Paragraph{Align: ctx.align, Quote: ctx.quote, Code: ctx.pre, Heading: ctx.heading, LeftIndent: ctx.indent}
	if !ctx.pre && ctx.heading == 0 && !ctx.inList {
		p.SpaceBefore, p.SpaceAfter, p.FirstIndent = ctx.before, ctx.after, ctx.first
	}
	if !ctx.pre {
		p.LineSpacing = ctx.line
	}
	if ctx.inList {
		if h.first && ctx.list != nil {
			l := *ctx.list
			l.Level = ctx.level
			if h.itemStart > 0 {
				l.Start = h.itemStart
			}
			p.List = &l
			ctx.list.Start = 0 // only the first item starts the numbers
			h.first, h.itemStart = false, 0
		} else {
			p.LeftIndent = listStep * float64(ctx.level+1)
		}
	}
	h.cur, h.curOut, h.curKeep = p, ctx.out, false
	return p
}

// flush ends the current paragraph.
func (h *htmlReader) flush() {
	p := h.cur
	if p == nil {
		return
	}
	h.cur = nil
	// A line break at the end of a block is not shown; on its own it is an
	// empty paragraph.
	blank := false
	if n := len(p.Runs); n > 0 && !p.Code && p.Runs[n-1].Image == nil && strings.HasSuffix(p.Runs[n-1].Text, "\n") {
		p.Runs[n-1].Text = strings.TrimSuffix(p.Runs[n-1].Text, "\n")
		blank = true
	}
	// Trim the white space at the edges of a paragraph.
	if !p.Code && !h.curKeep {
		for len(p.Runs) > 0 && p.Runs[0].Image == nil && strings.TrimLeft(p.Runs[0].Text, " ") == "" {
			p.Runs = p.Runs[1:]
		}
		if len(p.Runs) > 0 && p.Runs[0].Image == nil {
			p.Runs[0].Text = strings.TrimLeft(p.Runs[0].Text, " ")
		}
		for len(p.Runs) > 0 {
			last := &p.Runs[len(p.Runs)-1]
			if last.Image != nil {
				break
			}
			t := strings.TrimRight(last.Text, " ")
			if t != "" {
				last.Text = t
				break
			}
			p.Runs = p.Runs[:len(p.Runs)-1]
		}
	}
	if len(p.Runs) == 0 && p.List == nil && !p.Code && !blank {
		return
	}
	// The margins of two blocks are not added up: the largest one is the
	// space between them. Before the first block there is none.
	if p.SpaceBefore > 0 {
		blocks := h.doc.Blocks
		if h.curOut != nil {
			blocks = *h.curOut
		}
		above := p.SpaceBefore
		if len(blocks) > 0 {
			if prev, ok := blocks[len(blocks)-1].(*Paragraph); ok {
				above = prev.SpaceAfter
			}
		}
		p.SpaceBefore = math.Max(0, p.SpaceBefore-above)
	}
	h.add(h.curOut, p)
}

func attr(n *xhtml.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

// styleProps reads a style attribute.
func styleProps(s string) map[string]string {
	m := map[string]string{}
	for _, decl := range strings.Split(s, ";") {
		kv := strings.SplitN(decl, ":", 2)
		if len(kv) == 2 {
			m[strings.ToLower(strings.TrimSpace(kv[0]))] = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(kv[1]), "!important"))
		}
	}
	return m
}

// parseCSSColor reads a colour: a name, #rgb, #rrggbb, rgb() or hsl(). A
// colour that is partly transparent is what it looks like on white; nil is
// no colour, or a transparent one.
func parseCSSColor(s string) *Color {
	s = strings.ToLower(strings.TrimSpace(s))
	if v, ok := namedColors[s]; ok {
		return &Color{uint8(v >> 16), uint8(v >> 8), uint8(v)}
	}
	if strings.HasPrefix(s, "#") && (len(s) == 4 || len(s) == 5) {
		s = "#" + string([]byte{s[1], s[1], s[2], s[2], s[3], s[3]})
	}
	if strings.HasPrefix(s, "#") && len(s) == 9 {
		s = s[:7] // without the alpha
	}
	if c, ok := parseHexColor(s); ok {
		return c
	}
	open, end := strings.IndexByte(s, '('), strings.IndexByte(s, ')')
	if open < 0 || end < open || !strings.HasPrefix(s, "rgb") && !strings.HasPrefix(s, "hsl") {
		return nil
	}
	parts := strings.FieldsFunc(s[open+1:end], func(r rune) bool { return r == ',' || r == ' ' || r == '/' })
	if len(parts) < 3 {
		return nil
	}
	var v [4]float64
	v[3] = 1
	for i := 0; i < len(parts) && i < 4; i++ {
		f, err := strconv.ParseFloat(strings.TrimRight(parts[i], "%deg"), 64)
		if err != nil {
			return nil
		}
		percent := strings.HasSuffix(parts[i], "%")
		switch {
		case i == 3 && percent:
			f /= 100
		case s[0] == 'h' && (i == 1 || i == 2):
			f /= 100 // saturation and lightness
		case s[0] == 'r' && i < 3 && percent:
			f *= 2.55
		}
		v[i] = f
	}
	if s[0] == 'h' {
		v[0], v[1], v[2] = hslToRGB(v[0], v[1], v[2])
	}
	alpha := math.Max(0, math.Min(1, v[3]))
	if alpha == 0 {
		return nil // transparent
	}
	var c [3]uint8
	for i := range c {
		c[i] = uint8(math.Round(math.Max(0, math.Min(255, v[i]))*alpha + 255*(1-alpha)))
	}
	return &Color{c[0], c[1], c[2]}
}

// hslToRGB converts a hue in degrees and a saturation and lightness from 0
// to 1 to red, green and blue from 0 to 255.
func hslToRGB(h, s, l float64) (r, g, b float64) {
	h = math.Mod(math.Mod(h, 360)+360, 360) / 30
	a := s * math.Min(l, 1-l)
	f := func(n float64) float64 {
		k := math.Mod(n+h, 12)
		return 255 * (l - a*math.Max(-1, math.Min(math.Min(k-3, 9-k), 1)))
	}
	return f(0), f(8), f(4)
}

// tagStyle applies what a tag itself means to the style of its text.
func (h *htmlReader) tagStyle(n *xhtml.Node, r *Run) {
	switch n.DataAtom {
	case atom.B, atom.Strong:
		r.Bold = true
	case atom.I, atom.Em, atom.Cite, atom.Var, atom.Dfn, atom.Address:
		r.Italic = true
	case atom.U, atom.Ins:
		r.Underline = true
	case atom.S, atom.Del, atom.Strike:
		r.Strike = true
	case atom.Sub:
		r.Sub, r.Super = true, false
	case atom.Sup:
		r.Super, r.Sub = true, false
	case atom.Mark:
		r.Highlight = &Color{0xFF, 0xFF, 0x00}
	case atom.Small:
		if h.paste {
			r.Size = roundSize(h.size(r) / 1.2)
		}
	case atom.Big:
		if h.paste {
			r.Size = roundSize(h.size(r) * 1.2)
		}
	case atom.Font:
		if c := parseCSSColor(attr(n, "color")); c != nil {
			r.Color = c
		}
		if f := h.fontFamily(attr(n, "face")); f != "" {
			r.Font = f
		}
		if s := atoiDefault(attr(n, "size"), 0); s >= 1 && s <= 7 {
			r.Size = []float64{0, 7.5, 10, 12, 13.5, 18, 24, 36}[s]
		}
	}
}

// style applies a tag and its style attribute to the context of what is
// in it. The attribute comes last: <b style="font-weight: normal"> is not
// bold.
func (h *htmlReader) style(n *xhtml.Node, css map[string]string, ctx *htmlCtx) {
	parent := ctx.run
	h.tagStyle(n, &ctx.run)
	h.applyCSS(&ctx.run, &parent, css, ctx.heading > 0)
	if h.paste && (n.DataAtom == atom.Sup || n.DataAtom == atom.Sub) {
		ctx.run.Size = parent.Size // raised and lowered text is small already
	}
	switch css["white-space"] {
	case "pre", "pre-wrap", "break-spaces":
		ctx.keep = true
	case "normal", "nowrap", "pre-line":
		ctx.keep = false
	}
	switch css["white-space-collapse"] {
	case "preserve", "break-spaces":
		ctx.keep = true
	case "collapse", "preserve-breaks":
		ctx.keep = false
	}
	if v, ok := css["text-transform"]; ok {
		ctx.caps = v
	}
}

// paraStyle applies the style attribute of a block to its paragraphs: the
// line spacing and the indent of the first line.
func (h *htmlReader) paraStyle(css map[string]string, ctx *htmlCtx) {
	if v, ok := css["line-height"]; ok {
		ctx.line = h.lineSpacing(v, &ctx.run)
	}
	// Not the far indents that hide text.
	if pt, ok := h.length(css["text-indent"], &ctx.run); ok && math.Abs(pt) <= 144 {
		ctx.first = pt
	}
}

// length reads a length in points, also one in em: the font size.
func (h *htmlReader) length(v string, r *Run) (float64, bool) {
	v, unit := strings.ToLower(strings.TrimSpace(v)), 1.0
	switch {
	case strings.HasSuffix(v, "rem"):
		v, unit = strings.TrimSuffix(v, "rem"), 12
	case strings.HasSuffix(v, "em"):
		v, unit = strings.TrimSuffix(v, "em"), h.size(r)
	}
	pt, ok := parseLength(v)
	return pt * unit, ok
}

// lineSpacing converts a line-height to a multiple of single spacing, in
// steps of 0.05. Single spacing is a line-height of 1.15, which is what
// WriteHTML writes; near to it is single.
func (h *htmlReader) lineSpacing(v string, r *Run) float64 {
	v = strings.ToLower(strings.TrimSpace(v))
	var height float64
	if f, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSuffix(v, "%"), "em"), 64); err == nil {
		height = f
		if strings.HasSuffix(v, "%") {
			height /= 100
		}
	} else if pt, ok := parseLength(v); ok {
		height = pt / h.size(r)
	}
	spacing := math.Round(height/1.15*20) / 20
	if spacing < 0.5 || spacing > 0.89 && spacing < 1.11 {
		return 0
	}
	return math.Min(spacing, 3)
}

// applyCSS changes a run style with CSS. parent is the style around it,
// heading tells that it is the text of a heading.
func (h *htmlReader) applyCSS(r, parent *Run, css map[string]string, heading bool) {
	if v, ok := css["font-weight"]; ok {
		n, err := strconv.Atoi(v)
		r.Bold = v == "bold" || v == "bolder" || err == nil && n >= 600
	}
	if v, ok := css["font-style"]; ok {
		r.Italic = v == "italic" || v == "oblique"
	}
	// A line under or through text stays in what is inside it.
	for _, k := range []string{"text-decoration", "text-decoration-line"} {
		if v, ok := css[k]; ok {
			r.Underline = strings.Contains(v, "underline") || parent.Underline
			r.Strike = strings.Contains(v, "line-through") || parent.Strike
		}
	}
	if v, ok := css["color"]; ok {
		if c := parseCSSColor(v); c != nil || !h.paste {
			r.Color = c
		}
	}
	for _, k := range []string{"background-color", "background"} {
		// No colour shows the background of what is around it.
		if c := parseCSSColor(css[k]); c != nil {
			if h.paste && *c == (Color{0xFF, 0xFF, 0xFF}) {
				c = nil // the page is white
			}
			r.Highlight = c
		}
	}
	if fam := h.fontFamily(css["font-family"]); fam != "" {
		r.Font = fam
	}
	raised := false
	switch css["vertical-align"] {
	case "super":
		r.Super, r.Sub, raised = true, false, true
	case "sub":
		r.Super, r.Sub, raised = false, true, true
	}
	// A heading has the size of its level, raised text is small already.
	if v, ok := css["font-size"]; ok && !(h.paste && (heading || raised)) {
		if pt, ok := h.fontSize(v, r); ok {
			r.Size = roundSize(pt)
		}
	}
}

func roundSize(pt float64) float64 { return math.Round(pt*2) / 2 }

// size is the font size of a style, for sizes that are relative to it.
func (h *htmlReader) size(r *Run) float64 {
	switch {
	case r.Size > 0:
		return r.Size
	case h.opt.Size > 0:
		return h.opt.Size
	}
	return DefaultSize
}

// fontSizes are the sizes of the keywords of CSS, with medium as the 16px
// of browsers.
var fontSizes = map[string]float64{"xx-small": 6.75, "x-small": 7.5, "small": 10, "medium": 12, "large": 13.5,
	"x-large": 18, "xx-large": 24, "xxx-large": 36}

// fontSize reads a font-size in points. Sizes that are relative to the
// text around them (em, percentages, keywords) only count in pasted HTML:
// LibreOffice Writer does not read them from a file.
func (h *htmlReader) fontSize(v string, r *Run) (float64, bool) {
	v = strings.ToLower(v)
	if h.paste {
		rel := func(suffix string, unit float64) (float64, bool) {
			f, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(v, suffix)), 64)
			return f * unit, err == nil && f > 0
		}
		switch {
		case strings.HasSuffix(v, "rem"):
			return rel("rem", 12)
		case strings.HasSuffix(v, "em"):
			return rel("em", h.size(r))
		case strings.HasSuffix(v, "%"):
			return rel("%", h.size(r)/100)
		case v == "smaller":
			return h.size(r) / 1.2, true
		case v == "larger":
			return h.size(r) * 1.2, true
		}
		if pt, ok := fontSizes[v]; ok {
			return pt, true
		}
	}
	pt, ok := parseLength(v)
	return pt, ok && pt > 0
}

// fontFamily picks the font of a font-family list: the first one, or with
// PasteOptions.FontName the first one that is installed. It returns "" to
// keep the font.
func (h *htmlReader) fontFamily(list string) string {
	for _, fam := range strings.Split(list, ",") {
		fam = strings.Trim(strings.TrimSpace(fam), `'"`)
		switch strings.ToLower(fam) {
		case "monospace", "ui-monospace":
			return CodeFont
		case "serif", "ui-serif":
			if h.opt.FontName != nil {
				return h.opt.FontName("Times New Roman")
			}
			return ""
		case "", "inherit", "initial", "unset", "sans-serif":
			return ""
		}
		if h.opt.FontName == nil {
			return fam
		}
		if name := h.opt.FontName(fam); name != "" {
			return name
		}
	}
	return ""
}

func alignOf(n *xhtml.Node, css map[string]string, def Align) Align {
	v := strings.ToLower(attr(n, "align"))
	if s, ok := css["text-align"]; ok {
		v = strings.ToLower(s)
	}
	switch v {
	case "center":
		return AlignCenter
	case "right", "end":
		return AlignRight
	case "justify":
		return AlignJustify
	case "left", "start":
		return AlignLeft
	}
	return def
}

// marginLeft is the left indent of a block with a margin-left. In a
// blockquote the margin comes on top of the quote's own indent (see
// WriteHTML).
func marginLeft(css map[string]string, ctx htmlCtx) float64 {
	v, ok := css["margin-left"]
	if !ok {
		return ctx.indent
	}
	m, ok := parseLength(v)
	if !ok || strings.HasSuffix(v, "%") || m <= 0 {
		return ctx.indent
	}
	if ctx.quote && ctx.indent == 0 {
		return listStep/2 + m
	}
	return ctx.indent + m
}

func (h *htmlReader) block(n *xhtml.Node, ctx htmlCtx) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		h.node(c, ctx)
	}
}

func (h *htmlReader) node(n *xhtml.Node, ctx htmlCtx) {
	switch n.Type {
	case xhtml.TextNode:
		h.text(n.Data, ctx)
		return
	case xhtml.ElementNode:
	default:
		return
	}
	css := styleProps(attr(n, "style"))
	if css["display"] == "none" || css["visibility"] == "hidden" {
		return
	}
	inner := ctx
	h.style(n, css, &inner)
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Head, atom.Title, atom.Noscript, atom.Template, atom.Button, atom.Select, atom.Textarea, atom.Svg:
		return
	case atom.Input:
		// The box of a task list, as Markdown has them.
		if strings.EqualFold(attr(n, "type"), "checkbox") {
			box := "☐ "
			for _, a := range n.Attr {
				if strings.EqualFold(a.Key, "checked") {
					box = "☑ "
				}
			}
			h.text(box, ctx)
		}
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		h.flush()
		inner.heading = int(n.Data[1] - '0')
		inner.align = alignOf(n, css, ctx.align)
		inner.run.Bold = false
		if h.paste {
			inner.run.Size = 0 // the size of its level, which makes it a heading
		}
		h.paraStyle(css, &inner)
		h.block(n, inner)
		h.flush()
	case atom.P, atom.Div, atom.Section, atom.Article, atom.Header, atom.Footer, atom.Main, atom.Nav, atom.Aside,
		atom.Figure, atom.Figcaption, atom.Address, atom.Dd, atom.Dt, atom.Dl, atom.Center, atom.Form, atom.Fieldset, atom.Details, atom.Summary:
		h.flush()
		inner.align = alignOf(n, css, ctx.align)
		if n.DataAtom == atom.Center {
			inner.align = AlignCenter
		}
		inner.indent = marginLeft(css, ctx)
		if n.DataAtom == atom.Dd && inner.indent == ctx.indent {
			inner.indent += listStep / 2
		}
		inner.before, inner.after = h.margins(n, css, &inner.run)
		h.paraStyle(css, &inner)
		h.block(n, inner)
		h.flush()
	case atom.Br:
		if attr(n, "class") == "Apple-interchange-newline" {
			return // Chrome's mark for a selection that ends with a line
		}
		p := h.para(ctx)
		r := ctx.run
		r.Text = "\n"
		p.Runs = append(p.Runs, r)
	case atom.Hr:
		h.flush()
		h.add(ctx.out, &Paragraph{Rule: true, SpaceAfter: paraSpace})
	case atom.Blockquote:
		h.flush()
		inner.quote = true
		inner.indent = marginLeft(css, ctx)
		if ctx.quote && inner.indent == ctx.indent { // a quote in a quote
			inner.indent = math.Max(ctx.indent, listStep/2) + listStep/2
		}
		inner.before, inner.after = 0, paraSpace
		h.paraStyle(css, &inner)
		h.block(n, inner)
		h.flush()
	case atom.Pre:
		h.flush()
		h.preformatted(n, ctx, inner.run)
	case atom.Ul, atom.Ol, atom.Menu:
		h.flush()
		l := &List{Ordered: n.DataAtom == atom.Ol}
		if l.Ordered {
			l.Start = max(1, atoiDefault(attr(n, "start"), 1))
			switch attr(n, "type") {
			case "a":
				l.Format = LowerAlpha
			case "A":
				l.Format = UpperAlpha
			case "i":
				l.Format = LowerRoman
			case "I":
				l.Format = UpperRoman
			}
			switch css["list-style-type"] {
			case "lower-alpha", "lower-latin":
				l.Format = LowerAlpha
			case "upper-alpha", "upper-latin":
				l.Format = UpperAlpha
			case "lower-roman":
				l.Format = LowerRoman
			case "upper-roman":
				l.Format = UpperRoman
			}
		}
		if ctx.inList {
			inner.level = ctx.level + 1
		} else {
			inner.level = 0
		}
		inner.inList, inner.list = true, l
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == xhtml.ElementNode && c.DataAtom == atom.Li {
				h.item(c, inner)
			} else {
				h.node(c, inner)
			}
		}
		h.flush()
		if !ctx.inList {
			var blocks []Block
			if ctx.out != nil {
				blocks = *ctx.out
			} else {
				blocks = h.doc.Blocks
			}
			if k := len(blocks); k > 0 {
				if p, ok := blocks[k-1].(*Paragraph); ok && p.SpaceAfter == 0 {
					p.SpaceAfter = paraSpace
				}
			}
		}
	case atom.Li:
		// An item without its list, which is how Firefox copies a part of
		// a list: a bullet.
		ic := ctx
		ic.inList, ic.list, ic.level = true, &List{}, 0
		if ctx.inList {
			ic.level = ctx.level + 1
		}
		h.item(n, ic)
	case atom.Table:
		h.flush()
		inner.run.Highlight = ctx.run.Highlight // the colour of a cell is not that of its text
		h.table(n, inner)
	case atom.Img:
		if img := h.image(attr(n, "src")); img != nil {
			img.Alt = attr(n, "alt")
			// The size: a width, a height or both, in pixels as attributes.
			var size [2]float64
			for i, k := range []string{"width", "height"} {
				if v, ok := parseLength(attr(n, k)); ok && v > 0 {
					size[i] = v * 0.75
				}
				if v, ok := parseLength(css[k]); ok && v > 0 {
					size[i] = v
				}
			}
			ratio := img.Height / img.Width
			switch {
			case size[0] > 0 && size[1] > 0:
				img.Width, img.Height = size[0], size[1]
			case size[0] > 0:
				img.Width, img.Height = size[0], size[0]*ratio
			case size[1] > 0:
				img.Width, img.Height = size[1]/ratio, size[1]
			}
			if m := h.opt.MaxWidth; m > 0 && img.Width > m {
				img.Height, img.Width = img.Height*m/img.Width, m
			}
			p := h.para(ctx)
			p.Runs = append(p.Runs, Run{Image: img, Link: ctx.run.Link})
		} else if alt := attr(n, "alt"); alt != "" {
			h.text(alt, ctx)
		}
	case atom.Code, atom.Kbd, atom.Tt, atom.Samp:
		if !ctx.pre {
			inner.run.Font, inner.run.Size, inner.run.Highlight = CodeFont, CodeSize, &codeBackground
		}
		h.block(n, inner)
	case atom.A:
		if href := attr(n, "href"); href != "" && !strings.HasPrefix(strings.ToLower(href), "javascript:") {
			inner.run.Link = h.link(href)
		}
		h.block(n, inner)
	default:
		h.block(n, inner)
	}
}

// item reads a list item; ctx is that of its list.
func (h *htmlReader) item(n *xhtml.Node, ctx htmlCtx) {
	h.flush()
	h.first = true
	h.itemStart = atoiDefault(attr(n, "value"), 0)
	css := styleProps(attr(n, "style"))
	h.style(n, css, &ctx)
	h.paraStyle(css, &ctx)
	ctx.align = alignOf(n, css, ctx.align)
	h.block(n, ctx)
	if h.first { // an empty item
		h.para(ctx)
	}
	h.flush()
}

// preformatted reads a <pre>, which keeps its line breaks: one paragraph
// per line. In pasted HTML the text keeps its colours, which is how web
// pages highlight code; style is that of the <pre> itself.
func (h *htmlReader) preformatted(n *xhtml.Node, ctx htmlCtx, style Run) {
	if h.paste {
		style.Font, style.Size, style.Super, style.Sub = "", 0, false, false
		if style.Highlight != nil && luminance(*style.Highlight) > 0.5 {
			style.Highlight = nil // a light background: that of code here
		}
	} else {
		style = Run{}
	}
	var runs []Run
	var collect func(*xhtml.Node, Run)
	collect = func(x *xhtml.Node, style Run) {
		switch {
		case x.Type == xhtml.TextNode:
			style.Text = x.Data
			runs = append(runs, style)
		case x.Type == xhtml.ElementNode && x.DataAtom == atom.Br:
			style.Text = "\n"
			runs = append(runs, style)
		case x.Type == xhtml.ElementNode && h.paste:
			css := styleProps(attr(x, "style"))
			if css["display"] == "none" {
				return
			}
			c := htmlCtx{run: style}
			h.style(x, css, &c)
			if x.DataAtom == atom.Code && c.run.Highlight != nil && luminance(*c.run.Highlight) > 0.5 {
				c.run.Highlight = style.Highlight
			}
			style = c.run
			style.Font, style.Size = "", 0
			if href := attr(x, "href"); x.DataAtom == atom.A && href != "" {
				style.Link = h.link(href)
			}
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			collect(c, style)
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		collect(c, style)
	}
	lines := [][]Run{nil}
	for _, r := range runs {
		for i, part := range strings.Split(strings.ReplaceAll(r.Text, "\r\n", "\n"), "\n") {
			if i > 0 {
				lines = append(lines, nil)
			}
			if part != "" {
				r.Text = part
				lines[len(lines)-1] = append(lines[len(lines)-1], r)
			}
		}
	}
	// The line ends after <pre> and before </pre> are no lines.
	if len(lines) > 1 && len(lines[0]) == 0 {
		lines = lines[1:]
	}
	if k := len(lines); k > 1 && len(lines[k-1]) == 0 {
		lines = lines[:k-1]
	}
	for i, line := range lines {
		p := &Paragraph{Code: true, Quote: ctx.quote, Runs: line}
		if ctx.inList {
			p.LeftIndent = listStep * float64(ctx.level+1)
		}
		if i == len(lines)-1 {
			p.SpaceAfter = paraSpace
		}
		h.add(ctx.out, p)
	}
}

// margins are the space before and after the paragraphs of a block. In a
// file all paragraphs get the same space after them. Pasted HTML has what
// its margins say, where a <div> has none of its own: editors and mail
// programs make lines of them.
func (h *htmlReader) margins(n *xhtml.Node, css map[string]string, r *Run) (before, after float64) {
	if !h.paste {
		return 0, paraSpace
	}
	if n.DataAtom == atom.P {
		after = paraSpace
	}
	top, bottom := css["margin-top"], css["margin-bottom"]
	if m := strings.Fields(css["margin"]); len(m) > 0 {
		if top == "" {
			top = m[0]
		}
		if bottom == "" && len(m) > 2 {
			bottom = m[2]
		} else if bottom == "" {
			bottom = m[0]
		}
	}
	space := func(v string, def float64) float64 {
		if pt, ok := h.length(v, r); ok {
			return roundSize(math.Max(0, math.Min(pt, 24)))
		}
		return def
	}
	return space(top, 0), space(bottom, after)
}

func (h *htmlReader) text(s string, ctx htmlCtx) {
	keep := ctx.pre || ctx.keep
	if keep {
		s = strings.ReplaceAll(s, "\r\n", "\n")
		if h.cur == nil && strings.TrimSpace(s) == "" && strings.Contains(s, "\n") {
			return // the line ends between blocks
		}
	} else {
		s = collapseSpaces(s)
		if strings.TrimSpace(s) == "" && h.cur == nil {
			return // white space between blocks
		}
	}
	switch ctx.caps {
	case "uppercase":
		s = strings.ToUpper(s)
	case "lowercase":
		s = strings.ToLower(s)
	}
	p := h.para(ctx)
	h.curKeep = h.curKeep || keep
	r := ctx.run
	r.Text = s
	// No double spaces across runs, and none at the start of a line.
	if n := len(p.Runs); n > 0 && !keep && strings.HasPrefix(r.Text, " ") {
		if prev := p.Runs[n-1].Text; strings.HasSuffix(prev, " ") || strings.HasSuffix(prev, "\n") {
			r.Text = r.Text[1:]
		}
	}
	if r.Text != "" {
		p.Runs = append(p.Runs, r)
	}
}

func (h *htmlReader) table(n *xhtml.Node, ctx htmlCtx) {
	t := &Table{}
	var rows []*xhtml.Node
	var collect func(*xhtml.Node, bool)
	header := false
	collect = func(x *xhtml.Node, inHead bool) {
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != xhtml.ElementNode {
				continue
			}
			switch c.DataAtom {
			case atom.Thead:
				collect(c, true)
			case atom.Tbody, atom.Tfoot:
				collect(c, false)
			case atom.Tr:
				if inHead && len(rows) == 0 {
					header = true
				}
				rows = append(rows, c)
			case atom.Table:
				// nested tables are read as text of their cell
			}
		}
	}
	collect(n, false)
	// The caption is a centred paragraph above the table.
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xhtml.ElementNode && c.DataAtom == atom.Caption {
			cc := ctx
			cc.align = AlignCenter
			h.block(c, cc)
			h.flush()
		}
	}
	// A cell over more rows is an empty cell in the rows below it: covered
	// counts those rows, per column.
	var covered []int
	for ri, tr := range rows {
		var row Row
		col := 0
		skip := func() {
			for ; col < len(covered) && covered[col] > 0; col++ {
				covered[col]--
				row.Cells = append(row.Cells, Cell{Blocks: []Block{&Paragraph{}}})
			}
		}
		allTh := true
		for c := tr.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != xhtml.ElementNode || (c.DataAtom != atom.Td && c.DataAtom != atom.Th) {
				continue
			}
			if c.DataAtom == atom.Td {
				allTh = false
			}
			skip()
			var blocks []Block
			def := AlignLeft
			if c.DataAtom == atom.Th {
				def = AlignCenter // as browsers show a header cell
			}
			css := styleProps(attr(c, "style"))
			cctx := htmlCtx{out: &blocks, run: ctx.run, keep: ctx.keep, caps: ctx.caps, align: alignOf(c, css, def)}
			if css["display"] == "none" {
				continue
			}
			if c.DataAtom == atom.Th && ri > 0 {
				cctx.run.Bold = true // a header cell outside the header row
			}
			h.style(c, css, &cctx)
			h.paraStyle(css, &cctx)
			cctx.run.Highlight = ctx.run.Highlight // the colour of a cell is not that of its text
			h.block(c, cctx)
			h.flush()
			for _, b := range blocks {
				if p, ok := b.(*Paragraph); ok {
					p.SpaceAfter = 0
				}
			}
			if len(blocks) == 0 {
				blocks = []Block{&Paragraph{}}
			}
			span := max(1, atoiDefault(attr(c, "colspan"), 1))
			row.Cells = append(row.Cells, Cell{Blocks: blocks, Span: span})
			for k := col; k < col+span; k++ {
				for len(covered) <= k {
					covered = append(covered, 0)
				}
				covered[k] = max(0, atoiDefault(attr(c, "rowspan"), 1)-1)
			}
			col += span
		}
		skip()
		if ri == 0 && allTh && len(row.Cells) > 0 {
			header = true
		}
		t.Rows = append(t.Rows, row)
	}
	if len(t.Rows) == 0 {
		return
	}
	t.Header = header
	if h.paste && ctx.out == nil {
		t.ColWidths = h.columnWidths(t)
	}
	h.add(ctx.out, t)
}

// columnWidths shares the width of the page over the columns of a pasted
// table by what is in them, as a browser does: every column as wide as
// its longest line when that fits, and else at least its longest word.
// The widths of the text are estimates.
func (h *htmlReader) columnWidths(t *Table) []float64 {
	const padding, narrow = 16.0, 24.0
	width := func(p *Paragraph, bold bool) (line, word float64) {
		indent := p.LeftIndent
		if p.List != nil {
			indent = listStep * float64(p.List.Level+1)
		}
		at := indent
		for _, r := range p.Runs {
			if r.Image != nil {
				at += r.Image.Width
				line, word = math.Max(line, at), math.Max(word, indent+r.Image.Width)
				continue
			}
			char := 0.6 * h.size(&r)
			if r.Bold || bold {
				char *= 1.1
			}
			for i, l := range strings.Split(r.Text, "\n") {
				if i > 0 {
					at = indent
				}
				at += char * float64(utf8.RuneCountInString(l))
				line = math.Max(line, at)
				for _, w := range strings.Fields(l) {
					word = math.Max(word, indent+char*float64(utf8.RuneCountInString(w)))
				}
			}
		}
		return line, word
	}
	cols := t.Columns()
	lines, words := make([]float64, cols), make([]float64, cols)
	for ri, row := range t.Rows {
		col := 0
		for _, c := range row.Cells {
			if c.Span <= 1 && col < cols {
				var paras []*Paragraph
				flattenParagraphs(c.Blocks, &paras)
				for _, p := range paras {
					line, word := width(p, ri == 0 && t.Header)
					lines[col] = math.Max(lines[col], line)
					words[col] = math.Max(words[col], word)
				}
			}
			col += max(1, c.Span)
		}
	}
	page := h.opt.MaxWidth
	if page <= 0 {
		page = 468
	}
	var allLines, allWords float64
	for i := range lines {
		lines[i] = math.Max(lines[i]+padding, narrow)
		words[i] = math.Min(math.Max(words[i]+padding, narrow), lines[i])
		allLines += lines[i]
		allWords += words[i]
	}
	widths := make([]float64, cols)
	for i := range widths {
		switch {
		case allLines <= page:
			widths[i] = lines[i]
		case allWords >= page:
			widths[i] = words[i] * page / allWords
		default: // the room that is left goes to the columns that wrap
			widths[i] = words[i] + (lines[i]-words[i])*(page-allWords)/(allLines-allWords)
		}
		widths[i] = math.Round(widths[i]*2) / 2
	}
	return widths
}

func (h *htmlReader) image(src string) *Image {
	if h.paste {
		return h.pastedImage(src)
	}
	m := &mdReader{base: h.base}
	return m.image(src)
}

// ---- writing ----

// WriteHTML converts a document to an HTML page. Pictures are stored with
// save (embedded as data: URLs when it is nil).
func WriteHTML(d *Document, title string, save ImageSaver) ([]byte, error) {
	if save == nil {
		save = DataImageSaver
	}
	w := &htmlWriter{save: save}
	w.b.WriteString("<!DOCTYPE html>\n<html>\n<head>\n<meta charset=\"utf-8\">\n")
	w.b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	fmt.Fprintf(&w.b, "<title>%s</title>\n", html.EscapeString(title))
	w.b.WriteString(`<style>
body { font-family: Calibri, Carlito, "Segoe UI", Arial, sans-serif; font-size: 11pt; line-height: 1.3; max-width: 46em; margin: 2em auto; padding: 0 1em; color: #000; background: #fff; }
p { margin: 0 0 6pt; }
h1, h2, h3, h4, h5, h6 { margin: 12pt 0 3pt; }
h1 { font-size: 24pt; } h2 { font-size: 18pt; } h3 { font-size: 15pt; } h4 { font-size: 13pt; } h5 { font-size: 11.5pt; } h6 { font-size: 10.5pt; }
pre { font-family: Consolas, monospace; font-size: 10pt; background: #f0f0f0; padding: 4pt 6pt; margin: 0 0 6pt; white-space: pre-wrap; }
code { font-family: Consolas, monospace; font-size: 10pt; background: #f0f0f0; }
blockquote { color: #595959; margin: 0 0 6pt 18pt; }
table { border-collapse: collapse; margin: 3pt 0 6pt; }
td, th { border: 0.5pt solid #808080; padding: 3pt 5pt; vertical-align: top; }
th { text-align: left; }
ul, ol { margin: 0 0 6pt; padding-left: 36pt; }
li > ul, li > ol { margin: 0; padding-left: 36pt; }
img { max-width: 100%; }
hr { border: 0; border-top: 0.75pt solid #a0a0a0; margin: 6pt 0; }
</style>
</head>
<body>
`)
	w.blocks(d.Blocks)
	w.b.WriteString("</body>\n</html>\n")
	return w.b.Bytes(), w.err
}

type htmlWriter struct {
	b       bytes.Buffer
	save    ImageSaver
	err     error
	inQuote bool // in a blockquote, which indents by listStep/2
}

func (w *htmlWriter) blocks(blocks []Block) {
	nums := Numbering(blocks)
	for i := 0; i < len(blocks); i++ {
		switch v := blocks[i].(type) {
		case *Table:
			w.table(v)
		case *Paragraph:
			switch {
			case v.List != nil:
				i = w.list(blocks, i, nums) - 1
			case isCodePara(v):
				w.b.WriteString("<pre><code>")
				for ; i < len(blocks); i++ {
					p, ok := blocks[i].(*Paragraph)
					if !ok || !isCodePara(p) || p.List != nil {
						break
					}
					w.b.WriteString(html.EscapeString(p.Text()))
					w.b.WriteString("\n")
				}
				i--
				w.b.WriteString("</code></pre>\n")
			case isQuotePara(v):
				w.b.WriteString("<blockquote>\n")
				w.inQuote = true
				for ; i < len(blocks); i++ {
					p, ok := blocks[i].(*Paragraph)
					if !ok || !isQuotePara(p) || p.List != nil || isCodePara(p) {
						break
					}
					w.paragraph(p, "p")
				}
				w.inQuote = false
				i--
				w.b.WriteString("</blockquote>\n")
			default:
				w.paragraph(v, "")
			}
		}
	}
}

// list writes the list that starts at blocks[i], with its nested lists,
// and returns the index after it.
func (w *htmlWriter) list(blocks []Block, i int, nums map[*Paragraph]int) int {
	first := blocks[i].(*Paragraph)
	level := first.List.Level
	tag := "ul"
	if first.List.Ordered {
		tag = "ol"
	}
	w.b.WriteString("<" + tag)
	if first.List.Ordered {
		if n := nums[first]; n > 1 {
			fmt.Fprintf(&w.b, ` start="%d"`, n)
		}
		if t := []string{"", "a", "A", "i", "I"}[first.List.Format]; t != "" {
			fmt.Fprintf(&w.b, ` type="%s"`, t)
		}
	}
	w.b.WriteString(">\n")
	open := false
	for i < len(blocks) {
		p, ok := blocks[i].(*Paragraph)
		if !ok {
			break
		}
		switch {
		case p.List != nil && p.List.Level == level && p.List.Ordered == first.List.Ordered:
			if open {
				w.b.WriteString("</li>\n")
			}
			w.b.WriteString("<li>")
			w.inline(p.Runs)
			open = true
			i++
		case p.List != nil && p.List.Level > level && open:
			w.b.WriteString("\n")
			i = w.list(blocks, i, nums)
		case p.List == nil && open && p.LeftIndent >= listStep*float64(level+1) && !p.Quote:
			w.paragraph(p, "p") // a further paragraph of the item
			i++
		default:
			goto done
		}
	}
done:
	if open {
		w.b.WriteString("</li>\n")
	}
	w.b.WriteString("</" + tag + ">\n")
	return i
}

func (w *htmlWriter) paragraph(p *Paragraph, force string) {
	tag := "p"
	if force != "" {
		tag = force
	}
	if p.Heading > 0 {
		tag = "h" + strconv.Itoa(p.Heading)
	}
	if p.Rule {
		w.b.WriteString("<hr>\n")
		return
	}
	var style []string
	switch p.Align {
	case AlignCenter:
		style = append(style, "text-align: center")
	case AlignRight:
		style = append(style, "text-align: right")
	case AlignJustify:
		style = append(style, "text-align: justify")
	}
	indent := p.LeftIndent
	if w.inQuote {
		indent -= listStep / 2 // what the blockquote does not indent
	}
	if indent >= 0.5 && p.List == nil {
		style = append(style, fmt.Sprintf("margin-left: %gpt", round1(indent)))
	}
	if p.FirstIndent != 0 && p.List == nil {
		style = append(style, fmt.Sprintf("text-indent: %gpt", round1(p.FirstIndent)))
	}
	if p.LineSpacing > 0 && p.LineSpacing != 1 {
		style = append(style, fmt.Sprintf("line-height: %g", round1(p.LineSpacing*1.15)))
	}
	if p.PageBreakBefore {
		style = append(style, "break-before: page")
	}
	w.b.WriteString("<" + tag)
	if len(style) > 0 {
		w.b.WriteString(` style="` + strings.Join(style, "; ") + `"`)
	}
	w.b.WriteString(">")
	runs := p.Runs
	if p.Heading > 0 {
		runs = stripBold(runs)
		for i := range runs {
			if runs[i].Size == HeadingSize(p.Heading) {
				runs[i].Size = 0
			}
		}
	}
	if len(runs) == 0 {
		w.b.WriteString("<br>")
	}
	w.inline(runs)
	w.b.WriteString("</" + tag + ">\n")
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

func colorCSS(c Color) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

func (w *htmlWriter) inline(runs []Run) {
	for i := 0; i < len(runs); i++ {
		r := runs[i]
		if r.Image != nil {
			url, err := w.save(r.Image)
			if err != nil {
				if w.err == nil {
					w.err = err
				}
				continue
			}
			img := fmt.Sprintf(`<img src="%s" alt="%s" style="width: %gpt; height: %gpt">`,
				html.EscapeString(url), html.EscapeString(r.Image.Alt), round1(r.Image.Width), round1(r.Image.Height))
			if r.Link != "" {
				img = `<a href="` + html.EscapeString(r.Link) + `">` + img + `</a>`
			}
			w.b.WriteString(img)
			continue
		}
		text := html.EscapeString(r.Text)
		text = strings.ReplaceAll(text, "\n", "<br>")
		text = strings.ReplaceAll(text, "\t", "&emsp;")
		if strings.Contains(text, "  ") {
			text = strings.ReplaceAll(text, "  ", " &nbsp;")
		}
		var css []string
		mono := IsMonospace(r.Font)
		if r.Font != "" && !strings.EqualFold(r.Font, DefaultFont) && !mono {
			css = append(css, fmt.Sprintf("font-family: '%s'", strings.ReplaceAll(r.Font, "'", "")))
		}
		if r.Size > 0 && r.Size != DefaultSize && !(mono && r.Size == CodeSize) {
			css = append(css, fmt.Sprintf("font-size: %gpt", r.Size))
		}
		if r.Color != nil && *r.Color != quoteColor && *r.Color != ruleColor {
			css = append(css, "color: "+colorCSS(*r.Color))
		}
		if r.Highlight != nil && !(mono && *r.Highlight == codeBackground) {
			css = append(css, "background-color: "+colorCSS(*r.Highlight))
		}
		if mono {
			text = "<code>" + text + "</code>"
		}
		if len(css) > 0 {
			text = `<span style="` + strings.Join(css, "; ") + `">` + text + `</span>`
		}
		wrap := func(tag string) { text = "<" + tag + ">" + text + "</" + tag + ">" }
		if r.Strike {
			wrap("s")
		}
		if r.Underline && r.Link == "" {
			wrap("u")
		}
		if r.Italic {
			wrap("em")
		}
		if r.Bold {
			wrap("strong")
		}
		if r.Super {
			wrap("sup")
		} else if r.Sub {
			wrap("sub")
		}
		if r.Link != "" {
			text = `<a href="` + html.EscapeString(r.Link) + `">` + text + `</a>`
		}
		w.b.WriteString(text)
	}
}

func (w *htmlWriter) table(t *Table) {
	if len(t.Rows) == 0 {
		return
	}
	w.b.WriteString("<table>\n")
	for ri, row := range t.Rows {
		header := ri == 0 && t.Header
		w.b.WriteString("<tr>")
		for ci, c := range row.Cells {
			tag := "td"
			if header {
				tag = "th"
			}
			w.b.WriteString("<" + tag)
			if c.Span > 1 {
				fmt.Fprintf(&w.b, ` colspan="%d"`, c.Span)
			}
			align := AlignLeft
			if ci < len(t.Aligns) {
				align = t.Aligns[ci]
			}
			if len(c.Blocks) > 0 {
				if p, ok := c.Blocks[0].(*Paragraph); ok && p.Align != AlignLeft {
					align = p.Align
				}
			}
			switch {
			case align == AlignCenter:
				w.b.WriteString(` style="text-align: center"`)
			case align == AlignRight:
				w.b.WriteString(` style="text-align: right"`)
			case header: // a header cell is centred by default
				w.b.WriteString(` style="text-align: left"`)
			}
			w.b.WriteString(">")
			prevPara := false
			for _, blk := range c.Blocks {
				switch v := blk.(type) {
				case *Paragraph:
					if prevPara {
						w.b.WriteString("<br>")
					}
					runs := v.Runs
					if header {
						runs = stripBold(runs)
					}
					w.inline(runs)
					prevPara = true
				case *Table:
					w.b.WriteString("\n")
					w.table(v)
					prevPara = false
				}
			}
			w.b.WriteString("</" + tag + ">")
		}
		w.b.WriteString("</tr>\n")
	}
	w.b.WriteString("</table>\n")
}
