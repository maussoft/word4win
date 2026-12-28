//go:build windows

package ui

// Pasting HTML. RichEdit pastes rich text, plain text and pictures, but not
// the "HTML Format" that browsers put on the clipboard: of a web page it
// pastes the text only. So HTML is pasted here, converted to rich text by
// internal/doc.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/maussoft/word4win/internal/doc"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/win"
)

var (
	procOpenClipboard            = user32.NewProc("OpenClipboard")
	procCloseClipboard           = user32.NewProc("CloseClipboard")
	procGetClipboardData         = user32.NewProc("GetClipboardData")
	procRegisterClipboardFormatW = user32.NewProc("RegisterClipboardFormatW")
	procGlobalSize               = kernel32.NewProc("GlobalSize")
)

const (
	cfBitmap = 2
	cfDIB    = 8

	// The pictures of one paste: how long fetching all of them may take
	// and how large one may be.
	pictureTimeout = 15 * time.Second
	pictureLimit   = 32 << 20
)

var clipboardFormats = map[string]uintptr{}

// clipboardFormat returns the number of a clipboard format with a name.
func clipboardFormat(name string) uintptr {
	f, ok := clipboardFormats[name]
	if !ok {
		f, _, _ = procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(utf16Ptr(name))))
		clipboardFormats[name] = f
	}
	return f
}

func clipboardHas(format uintptr) bool {
	r, _, _ := procIsClipboardFormatAvailable.Call(format)
	return r != 0
}

// clipboardData returns what the clipboard has in a format; nil when it
// has nothing.
func clipboardData(owner win.HWND, format uintptr) []byte {
	// Another program can have the clipboard open for a moment.
	for try := 0; ; try++ {
		if r, _, _ := procOpenClipboard.Call(uintptr(owner)); r != 0 {
			break
		}
		if try == 10 {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer procCloseClipboard.Call()
	h, _, _ := procGetClipboardData.Call(format)
	if h == 0 {
		return nil
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		return nil
	}
	defer procGlobalUnlock.Call(h)
	n, _, _ := procGlobalSize.Call(h)
	return bytes.Clone(unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&p))), int(n)))
}

// pasteHTML pastes the HTML of the clipboard with its formatting: lists,
// tables, links, pictures, fonts and colours. It returns false when there
// is no HTML, or when the clipboard also has what RichEdit pastes better
// itself: rich text (of Word and other editors) or, when the HTML is only
// a picture, that picture.
func (a *App) pasteHTML() bool {
	html := clipboardFormat("HTML Format")
	if !clipboardHas(html) || clipboardHas(clipboardFormat("Rich Text Format")) {
		return false
	}
	data := clipboardData(a.wnd.Hwnd(), html)
	if len(data) == 0 {
		return false
	}
	if (clipboardHas(cfDIB) || clipboardHas(cfBitmap)) && doc.ClipboardHTMLIsPicture(data) {
		return false
	}
	// The pictures of a web page are not on the clipboard, only their
	// addresses: nothing is downloaded without asking.
	web := doc.ClipboardHTMLPictures(data)
	download := len(web) > 0 && a.confirmDownload(web)
	restore := waitCursor()
	defer restore()
	// A line of text that is pasted into a paragraph gets the font and the
	// size at the caret, where it has none of its own.
	font, size := "", 0.0
	cf := a.re.CharFormat()
	if cf.Mask&cfmFace != 0 {
		font = cf.face()
	}
	if cf.Mask&cfmSize != 0 {
		size = float64(cf.Height) / 20
	}
	ctx, cancel := context.WithTimeout(context.Background(), pictureTimeout)
	defer cancel()
	d := doc.ReadClipboardHTML(data, doc.PasteOptions{
		Fetch: func(address string) ([]byte, error) {
			if !download && !strings.HasPrefix(address, "file:") {
				return nil, errors.New("not downloaded")
			}
			return fetchPicture(ctx, a.version, address)
		},
		FontName: installedFont,
		MaxWidth: a.textWidth(),
	})
	if d == nil {
		return false
	}
	d.TextWidth = a.textWidth()
	a.insertRTF(doc.WriteRTFFragment(d, font, size))
	a.re.ScrollCaret()
	return true
}

// insertRTF replaces the selection with RTF of paragraphs.
//
// The text after the caret stays in the paragraph that it was in, so that
// paragraph keeps its format. RTF only tells the format of the paragraphs
// that end in it, and what is inserted last can leave its own behind (a
// bullet after a list, the tab stop of a horizontal line).
func (a *App) insertRTF(rtf []byte) {
	before := a.re.ParaFormat()
	a.re.SetRTF(rtf, true)
	if after := a.re.ParaFormat(); after.Mask == before.Mask && after != before {
		a.re.SetParaFormat(&before)
	}
}

// confirmDownload asks whether the pictures of what is pasted may be
// downloaded from the web; Yes is the default. With No the text is pasted
// without them.
func (a *App) confirmDownload(addresses []string) bool {
	// Where they come from: at most three sites by name.
	var hosts []string
	seen := map[string]bool{}
	for _, address := range addresses {
		if u, err := url.Parse(address); err == nil && u.Hostname() != "" && !seen[u.Hostname()] {
			seen[u.Hostname()] = true
			hosts = append(hosts, u.Hostname())
		}
	}
	from := strings.Join(hosts, ", ")
	if len(hosts) > 3 {
		from = fmt.Sprintf("%s and %d more", strings.Join(hosts[:3], ", "), len(hosts)-3)
	}
	text := fmt.Sprintf("What you paste has %d pictures on the web (%s).\n\nDo you want to download them?", len(addresses), from)
	if len(addresses) == 1 {
		text = fmt.Sprintf("What you paste has a picture on the web (%s).\n\nDo you want to download it?", from)
	}
	ret, _ := a.wnd.Hwnd().MessageBox(text, appName, co.MB_YESNO|co.MB_ICONQUESTION)
	return ret == co.ID_YES
}

// isPasteKey tells whether a key that is pressed pastes: Ctrl+V or
// Shift+Insert. RichEdit pastes on those without a WM_PASTE.
func isPasteKey(vk co.VK) bool {
	ctrl, shift, alt := keyDown(co.VK_CONTROL), keyDown(co.VK_SHIFT), keyDown(co.VK_MENU)
	return vk == 'V' && ctrl && !shift && !alt || vk == co.VK_INSERT && shift && !ctrl && !alt
}

// fetchPicture gets a picture of pasted HTML, from the web or from a file.
func fetchPicture(ctx context.Context, version, address string) ([]byte, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "file" {
		// file:///C:/Users/me/picture.png
		return os.ReadFile(strings.TrimPrefix(filepath.FromSlash(u.Path), `\`))
	}
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", appName+"/"+version)
	req.Header.Set("Accept", "image/png,image/jpeg,image/gif,image/bmp,image/webp;q=0.9,*/*;q=0.5")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, pictureLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > pictureLimit {
		return nil, errors.New("picture too large")
	}
	return data, nil
}

var fontNames struct {
	once sync.Once
	list []string
	byID map[string]string // by the name in lower case
}

// fontFamilies lists the installed font families, as GDI knows them.
func fontFamilies() []string {
	fontNames.once.Do(func() {
		fontNames.byID = map[string]string{}
		hdc, _, _ := procGetDC.Call(0)
		defer procReleaseDC.Call(0, hdc)
		lf := logFont{CharSet: 1} // DEFAULT_CHARSET
		cb := syscall.NewCallback(func(elf *logFont, tm uintptr, fontType uint32, lparam uintptr) uintptr {
			name := elf.face()
			if id := strings.ToLower(name); name != "" && name[0] != '@' && fontNames.byID[id] == "" {
				fontNames.byID[id] = name
				fontNames.list = append(fontNames.list, name)
			}
			return 1
		})
		procEnumFontFamiliesExW.Call(hdc, uintptr(unsafe.Pointer(&lf)), cb, 0, 0)
	})
	return fontNames.list
}

// installedFont returns the name of an installed font as it is written;
// "" when there is no such font.
func installedFont(family string) string {
	fontFamilies()
	return fontNames.byID[strings.ToLower(family)]
}
