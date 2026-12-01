package doc

import (
	"bytes"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// PasteOptions tell how the HTML of the clipboard becomes a document.
type PasteOptions struct {
	// Fetch gets a picture by its URL (http, https or file). It is called
	// for several pictures at the same time. Without it only the pictures
	// that are in the HTML itself (data: URLs) are read.
	Fetch func(url string) ([]byte, error)
	// FontName returns the name of an installed font, or "" when there is
	// no such font: of a list of fonts the first one that is there is
	// taken. Without it the first of the list is taken.
	FontName func(family string) string
	// MaxWidth is the width of the widest picture, in points; 0 is no
	// limit.
	MaxWidth float64
}

// ReadClipboardHTML converts the HTML of the clipboard to a document. That
// is what browsers copy, in the "HTML Format" of Windows: a few lines that
// tell where the copied fragment is, and a page with the fragment in it.
// It returns nil when there is nothing to paste in it.
//
// Other than ReadHTML it reads what a page looks like more than what a
// file says: font sizes relative to the text around them, the space
// between paragraphs, the colours of highlighted code and the pictures of
// the web. Then it makes the paragraphs those of the styles of the editor
// (see styles), and leaves out the text colours that cannot be read on
// the white page.
func ReadClipboardHTML(data []byte, opt PasteOptions) *Document {
	h, body := pasteReader(data, opt)
	if h == nil {
		return nil
	}
	d := h.doc
	h.fetch(body)
	h.block(body, htmlCtx{after: paraSpace})
	h.flush()
	d.Normalize()
	styles(d)
	d.Normalize()
	var paras []*Paragraph
	flattenParagraphs(d.Blocks, &paras)
	empty := true
	for _, p := range paras {
		empty = empty && len(p.Runs) == 0 && p.List == nil && !p.Rule
		legible(p)
	}
	if empty {
		return nil
	}
	return d
}

// pasteReader makes the reader of the HTML of the clipboard, and what it
// reads: the fragment that was copied.
func pasteReader(data []byte, opt PasteOptions) (*htmlReader, *xhtml.Node) {
	page, source := clipboardPage(data)
	root, err := xhtml.Parse(bytes.NewReader(page))
	if err != nil {
		return nil, nil
	}
	fragmentOnly(root)
	h := &htmlReader{doc: &Document{}, paste: true, opt: opt}
	h.source, _ = url.Parse(source)
	body := findElement(root, atom.Body)
	if body == nil {
		body = root
	}
	return h, body
}

// ClipboardHTMLPictures returns the addresses of the pictures on the web
// in the HTML of the clipboard: what ReadClipboardHTML asks Fetch for,
// apart from the pictures in files. It is there to ask before anything is
// downloaded.
func ClipboardHTMLPictures(data []byte) []string {
	h, body := pasteReader(data, PasteOptions{})
	if h == nil {
		return nil
	}
	var web []string
	for _, u := range h.pictures(body) {
		if !strings.HasPrefix(u, "file:") {
			web = append(web, u)
		}
	}
	return web
}

// ClipboardHTMLIsPicture tells whether the HTML of the clipboard is one or
// more pictures without text, which is what "Copy image" of a browser
// gives, next to the picture itself.
func ClipboardHTMLIsPicture(data []byte) bool {
	page, _ := clipboardPage(data)
	root, err := xhtml.Parse(bytes.NewReader(page))
	if err != nil {
		return false
	}
	fragmentOnly(root)
	pictures, text := 0, false
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		switch {
		case n.Type == xhtml.TextNode:
			text = text || strings.TrimSpace(n.Data) != ""
		case n.DataAtom == atom.Img:
			pictures++
		case n.DataAtom == atom.Head || n.DataAtom == atom.Script || n.DataAtom == atom.Style:
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return pictures > 0 && !text
}

var (
	clipboardHeader = regexp.MustCompile(`^([A-Za-z]+):(.*?)\r?\n`)
	startFragment   = regexp.MustCompile(`<!--\s*StartFragment\s*-->`)
	endFragment     = regexp.MustCompile(`<!--\s*EndFragment\s*-->`)
	tableParts      = regexp.MustCompile(`(?i)^\s*<(tr|td|th|tbody|thead|tfoot|caption|colgroup|col)[\s>]`)
)

// clipboardPage takes the page out of the "HTML Format" of the clipboard,
// with the fragment that was copied between <!--StartFragment--> and
// <!--EndFragment-->, and the address of the page it was copied from. The
// format starts with lines like "StartFragment:0000000141", the offsets in
// bytes of the page and the fragment; the text is UTF-8.
func clipboardPage(data []byte) (page []byte, source string) {
	if i := bytes.IndexByte(data, 0); i >= 0 {
		data = data[:i]
	}
	offsets := map[string]int{}
	start := 0
	for bytes.HasPrefix(data, []byte("Version:")) {
		m := clipboardHeader.FindSubmatch(data[start:])
		if m == nil {
			break
		}
		start += len(m[0])
		value := strings.TrimSpace(string(m[2]))
		if string(m[1]) == "SourceURL" {
			source = value
		} else if n, err := strconv.Atoi(value); err == nil {
			offsets[string(m[1])] = n
		}
	}
	page = data[start:]
	if !startFragment.Match(page) {
		// No marks: the offsets tell where the fragment is.
		from, to := offsets["StartFragment"], offsets["EndFragment"]
		if start == 0 || from < start || to < from || to > len(data) {
			return page, source // only a fragment
		}
		page = bytes.Join([][]byte{data[start:from], []byte("<!--StartFragment-->"), data[from:to],
			[]byte("<!--EndFragment-->"), data[to:]}, nil)
	}
	// Rows and cells without their table are no HTML: give them one.
	from := startFragment.FindIndex(page)
	to := endFragment.FindIndex(page)
	if to == nil {
		to = []int{len(page), len(page)}
	}
	before := bytes.ToLower(page[:from[0]])
	if from[1] <= to[0] && tableParts.Match(page[from[1]:to[0]]) &&
		bytes.Count(before, []byte("<table")) <= bytes.Count(before, []byte("</table")) {
		page = bytes.Join([][]byte{page[:from[1]], []byte("<table>"), page[from[1]:to[0]], []byte("</table>"), page[to[0]:]}, nil)
	}
	return page, source
}

// fragmentOnly leaves of the page of the clipboard what is between the
// StartFragment and EndFragment comments, with the elements that they are
// in: those tell that the fragment is part of a list, a table or a link.
func fragmentOnly(root *xhtml.Node) {
	var from, to *xhtml.Node
	var find func(*xhtml.Node)
	find = func(n *xhtml.Node) {
		if n.Type == xhtml.CommentNode {
			switch strings.TrimSpace(n.Data) {
			case "StartFragment":
				if from == nil {
					from = n
				}
			case "EndFragment":
				to = n
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			find(c)
		}
	}
	find(root)
	for n := from; n != nil && n.Parent != nil; n = n.Parent {
		for n.PrevSibling != nil {
			n.Parent.RemoveChild(n.PrevSibling)
		}
	}
	for n := to; n != nil && n.Parent != nil; n = n.Parent {
		for n.NextSibling != nil {
			n.Parent.RemoveChild(n.NextSibling)
		}
	}
}

// link is the address of a link: in pasted HTML a relative one is
// relative to the page it was copied from.
func (h *htmlReader) link(href string) string {
	if h.source == nil || !h.source.IsAbs() {
		return href
	}
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return href
	}
	return h.source.ResolveReference(u).String()
}

// address makes the URL of a picture complete; "" when it is not one to
// fetch. A page of the web cannot make word4win read files: a picture in a
// file is only read for a page that is a file itself, and never from
// another computer.
func (h *htmlReader) address(src string) string {
	u, err := url.Parse(strings.TrimSpace(src))
	if err != nil || src == "" {
		return ""
	}
	local := false
	if h.source != nil {
		u = h.source.ResolveReference(u)
		local = h.source.Scheme == "file"
	}
	switch {
	case u.Scheme == "http" || u.Scheme == "https":
		return u.String()
	case u.Scheme == "file" && local && (u.Host == "" || u.Host == "localhost"):
		return u.String()
	}
	return ""
}

// The most pictures that are fetched for one paste, and how many at a time.
const (
	maxFetch      = 100
	fetchParallel = 6
)

// pictures lists the addresses of the pictures to fetch, each one once.
func (h *htmlReader) pictures(body *xhtml.Node) []string {
	var urls []string
	seen := map[string]bool{}
	var find func(*xhtml.Node)
	find = func(n *xhtml.Node) {
		if n.DataAtom == atom.Img && len(urls) < maxFetch {
			if u := h.address(attr(n, "src")); u != "" && !seen[u] {
				seen[u] = true
				urls = append(urls, u)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			find(c)
		}
	}
	find(body)
	return urls
}

// fetch gets the pictures of the page, a few at a time.
func (h *htmlReader) fetch(body *xhtml.Node) {
	if h.opt.Fetch == nil {
		return
	}
	h.images = map[string]*Image{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	limit := make(chan struct{}, fetchParallel)
	for _, u := range h.pictures(body) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			limit <- struct{}{}
			img := fetchImage(h.opt.Fetch, u)
			<-limit
			mu.Lock()
			h.images[u] = img
			mu.Unlock()
		}()
	}
	wg.Wait()
}

// fetchImage gets one picture; nil when that fails or it is no picture.
func fetchImage(fetch func(string) ([]byte, error), u string) (img *Image) {
	defer func() {
		if recover() != nil { // a picture that its decoder cannot handle
			img = nil
		}
	}()
	data, err := fetch(u)
	if err != nil {
		return nil
	}
	img, err = LoadImage(data)
	if err != nil {
		return nil
	}
	return img
}

// pastedImage is the picture of an <img> in pasted HTML.
func (h *htmlReader) pastedImage(src string) *Image {
	src = strings.TrimSpace(src)
	if strings.HasPrefix(src, "data:") {
		return (&mdReader{}).image(src)
	}
	img := h.images[h.address(src)]
	if img == nil {
		return nil
	}
	c := *img // the same picture can be there more than once, in other sizes
	return &c
}

// luminance is how light a colour is, from 0 (black) to 1 (white).
func luminance(c Color) float64 {
	lin := func(v uint8) float64 {
		f := float64(v) / 255
		if f <= 0.03928 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

// legible takes away the text colours of a paragraph that cannot be read
// on their background: the text of a dark web page is light, and it is
// pasted without the background of that page, on a white one.
func legible(p *Paragraph) {
	for i := range p.Runs {
		r := &p.Runs[i]
		if r.Color == nil {
			continue
		}
		ground := 1.0
		if r.Highlight != nil {
			ground = luminance(*r.Highlight)
		}
		text := luminance(*r.Color)
		if contrast := (math.Max(text, ground) + 0.05) / (math.Min(text, ground) + 0.05); contrast < 1.5 {
			r.Color = nil
		}
	}
}

// styles makes the paragraphs of pasted HTML those of the styles of the
// editor, as near as their look allows: Normal, Heading 1 to 6, Quote and
// Code. A web page has its own font, size and colour on all of its text;
// pasted, that text is Normal. What differs from it stays: bold, italic,
// another colour, a larger or smaller size. So the pasted text looks like
// the text around it, and saves as the same headings, quotes and code.
func styles(d *Document) {
	var all []*Paragraph
	flattenParagraphs(d.Blocks, &all)

	// Code is a paragraph of text in a fixed-width font, and the empty
	// lines in it.
	for i, blk := range d.Blocks {
		p, ok := blk.(*Paragraph)
		if !ok || p.Code || p.Heading > 0 || p.List != nil || p.Rule {
			continue
		}
		if len(p.Runs) == 0 {
			prev, _ := d.Blocks[max(i-1, 0)].(*Paragraph)
			next, _ := d.Blocks[min(i+1, len(d.Blocks)-1)].(*Paragraph)
			p.Code = i > 0 && prev != nil && prev.Code && next != nil && next != p && isCodePara(next)
			continue
		}
		if isCodePara(p) {
			p.Code = true
			// The colours of a dark editor are for its dark background.
			if g := p.Runs[0].Highlight; g != nil && luminance(*g) < 0.5 {
				for k := range p.Runs {
					p.Runs[k].Color = nil
				}
			}
		}
	}

	// The style of the page: what most of its text has. Code and headings
	// have their own.
	fonts, sizes, colors, grounds, codeColors := map[string]int{}, map[float64]int{}, map[Color]int{}, map[Color]int{}, map[Color]int{}
	text, code := 0, 0
	for _, p := range all {
		for _, r := range p.Runs {
			n := len(strings.TrimSpace(r.Text))
			switch {
			case r.Image != nil || n == 0:
			case p.Code:
				code += n
				if r.Color != nil {
					codeColors[*r.Color] += n
				}
			case p.Heading == 0 && !IsMonospace(r.Font):
				text += n
				fonts[r.Font] += n
				sizes[r.Size] += n
				if r.Highlight != nil {
					grounds[*r.Highlight] += n
				}
				if r.Color != nil && r.Link == "" {
					colors[*r.Color] += n
				}
			}
		}
	}
	font, size := most(fonts), most(sizes)
	color, colored := mostColor(colors, text)
	ground, grounded := mostColor(grounds, text)
	codeColor, codeColored := mostColor(codeColors, code)

	// A paragraph of large bold text is a heading.
	body := size
	if body == 0 {
		body = DefaultSize
	}
	for _, blk := range d.Blocks {
		p, ok := blk.(*Paragraph)
		if !ok || p.Code || p.Heading > 0 || p.List != nil || p.Quote || p.Rule || len([]rune(p.Text())) > 200 {
			continue
		}
		large := 0.0
		for _, r := range p.Runs {
			if r.Image == nil && strings.TrimSpace(r.Text) != "" && (!r.Bold || large != 0 && r.Size != large) {
				large = -1
				break
			} else if r.Image == nil && strings.TrimSpace(r.Text) != "" {
				large = r.Size
			}
		}
		if large < 1.15*body {
			continue
		}
		p.Heading = 1
		for level := 2; level <= 4; level++ {
			if math.Abs(HeadingSize(level)/DefaultSize-large/body) < math.Abs(HeadingSize(p.Heading)/DefaultSize-large/body) {
				p.Heading = level
			}
		}
		for i := range p.Runs {
			p.Runs[i].Bold, p.Runs[i].Size = false, 0
		}
	}

	for _, p := range all {
		// In a heading and a quote the font and the colour of all of its
		// text are those of the style.
		own := p.Heading > 0 || p.Quote
		ownFont, ownColor := "", (*Color)(nil)
		for i, r := range p.Runs {
			if r.Image != nil || r.Link != "" {
				continue
			}
			if i == 0 || ownFont == r.Font {
				ownFont = r.Font
			} else {
				ownFont = "\x00"
			}
			if i == 0 || sameColor(ownColor, r.Color) {
				ownColor = r.Color
			} else {
				ownColor = &Color{1, 2, 3}
				own = false
			}
		}
		for i := range p.Runs {
			r := &p.Runs[i]
			if r.Image != nil {
				continue
			}
			if r.Link != "" {
				r.Color, r.Underline = nil, false // a link looks like the links here
			}
			mono := IsMonospace(r.Font)
			switch {
			case p.Code:
				r.Font, r.Size, r.Highlight = "", 0, nil
				if codeColored && r.Color != nil && *r.Color == codeColor {
					r.Color = nil
				}
			case mono: // code in a line: as it was read
			default:
				if r.Font == font || p.Heading > 0 && r.Font == ownFont {
					r.Font = ""
				}
				switch {
				case r.Size == size || p.Heading > 0:
					r.Size = 0
				case r.Size > 0 && size > 0:
					r.Size = roundSize(r.Size * DefaultSize / size)
				}
				if grounded && r.Highlight != nil && *r.Highlight == ground {
					r.Highlight = nil // the background of the page
				}
			}
			// Not light text of a dark page that keeps its dark background.
			dark := r.Highlight != nil && luminance(*r.Highlight) < 0.5
			if r.Color != nil && !dark && (colored && *r.Color == color || own && sameColor(r.Color, ownColor)) {
				r.Color = nil
			}
		}
	}

	// The space between paragraphs is that of the styles: 6 points after
	// a paragraph, or none where the page had none (lines of a <div>).
	// Margins and line heights of the page are not kept.
	spacing := func(blocks []Block) {
		for i, blk := range blocks {
			p, ok := blk.(*Paragraph)
			if !ok {
				continue
			}
			next, _ := blocks[min(i+1, len(blocks)-1)].(*Paragraph)
			if next == p {
				next = nil
			}
			gap := p.SpaceAfter
			if next != nil {
				gap += next.SpaceBefore
			}
			switch {
			case p.Heading > 0:
				p.SpaceAfter = 0 // the writers give a heading its own
			case p.Code && next != nil && next.Code:
				p.SpaceAfter = 0
			case p.Code || gap > 0:
				p.SpaceAfter = paraSpace
			default:
				p.SpaceAfter = 0
			}
			p.SpaceBefore, p.LineSpacing = 0, 0
		}
	}
	spacing(d.Blocks)
	for _, p := range all {
		p.SpaceBefore, p.LineSpacing = 0, 0
	}
}

// most returns the key with the highest count; the zero value when there
// is none.
func most[K comparable](counts map[K]int) K {
	var best K
	n := 0
	for k, c := range counts {
		if c > n {
			best, n = k, c
		}
	}
	return best
}

// mostColor returns the colour that more than half of the text has (of
// all characters), when that is a colour of plain text or of a page:
// black, white or a grey, also a tinted one. A real colour is never the
// style of a page.
func mostColor(counts map[Color]int, all int) (Color, bool) {
	c := most(counts)
	grey := int(max(c.R, c.G, c.B))-int(min(c.R, c.G, c.B)) <= 48
	return c, grey && counts[c]*2 > all
}
