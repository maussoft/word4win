//go:build windows

package ui

import (
	_ "embed"

	"github.com/maussoft/word4win/internal/doc"
)

// With --demo word4win opens a document that is made up, to make a
// screenshot without one of the user. The settings of the user are not
// read, and nothing is saved. The document has no name, so Save asks for one.

//go:embed demo.md
var demoText []byte

func (a *App) openDemo() {
	d, _, err := doc.ReadFile("demo.md", demoText)
	if err != nil {
		return
	}
	d.TextWidth = a.textWidth()
	a.re.SetRTF(doc.WriteRTF(d), false)
	a.re.send(emEmptyUndoBuffer, 0, 0)
	a.re.SetSelection(0, 0)
	a.re.SetModified(false)
	a.updateTitle()
	a.updateFormat()
	a.countWords()
}
