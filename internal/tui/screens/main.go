package screens

import (
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

type Main struct {
	Form          *tview.Form
	Message       *tview.TextView
	Notifications *tview.Button
}

func NewMain(username string, status *tview.TextView, onBrowse, onLibrary, onCheck, onLogout, onQuit func()) *Main {
	form := tview.NewForm()
	form.SetBorder(true).SetTitle(" MangaHub ")
	screen := &Main{
		Form:    form,
		Message: tview.NewTextView(),
	}
	screen.Form.AddTextView("Signed in as", username, 0, 1, false, false)
	screen.Form.AddButton("Manga Browser", onBrowse)
	screen.Form.AddButton("My Library", onLibrary)
	screen.Form.AddButton("Check session", onCheck)
	screen.Form.AddButton("Logout", onLogout)
	screen.Form.AddButton("Quit", onQuit)
	status.SetTextAlign(tview.AlignCenter)
	return screen
}

func (s *Main) AddNotifications(open func()) {
	s.Form.SetHorizontal(true)
	s.Form.AddButton("Notifications", open)
	s.Notifications = s.Form.GetButton(s.Form.GetButtonCount() - 1)
}

func (s *Main) View(status *tview.TextView) tview.Primitive {
	return tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(s.Form, 0, 1, true).
		AddItem(s.Message, 1, 0, false).
		AddItem(status, 1, 0, false)
}

func (s *Main) SetBusy(busy bool) {
	for i := 0; i < s.Form.GetButtonCount(); i++ {
		s.Form.GetButton(i).SetDisabled(busy)
	}
}

func (s *Main) SetMessage(message string, isError bool) {
	color := tcell.ColorGreen
	if isError {
		color = tcell.ColorRed
	}
	s.Message.SetTextColor(color).SetText(message)
}
