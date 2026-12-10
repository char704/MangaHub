package tui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/ThanhThien334/MangaHub/internal/client"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

var readingStatuses = []string{"plan_to_read", "reading", "completed", "dropped"}

type libraryView struct {
	*tview.Flex
	table   *tview.Table
	message *tview.TextView
	sync    *tview.TextView
	visible []string
}

func (a *App) openLibrary() {
	s := a.personal
	if s.view == nil {
		v := &libraryView{
			Flex:    tview.NewFlex().SetDirection(tview.FlexRow),
			table:   tview.NewTable().SetFixed(1, 0).SetSelectable(true, false),
			message: tview.NewTextView(),
			sync:    tview.NewTextView(),
		}
		v.SetBorder(true).SetTitle(" My Library ")
		v.AddItem(v.sync, 1, 0, false).
			AddItem(v.message, 2, 0, false).
			AddItem(v.table, 0, 1, true).
			AddItem(tview.NewTextView().SetText("Enter: details  s: status  +/-: chapter  c: set chapter  d: delete\nr: refresh/retry  Esc: back"), 3, 0, false).
			AddItem(a.status, 1, 0, false)
		v.table.SetSelectedFunc(func(row, _ int) {
			if row > 0 && row <= len(s.items) {
				a.openDetails(s.items[row-1].MangaID)
			}
		})
		s.view = v
		a.pages.AddPage("library", v, true, false)
	}
	a.Navigate("library")
	a.ui.SetFocus(s.view.table)
	if !s.loaded {
		a.refreshLibrary(s)
	}
	a.renderLibrary()
}

func (a *App) renderLibrary() {
	s := a.personal
	if s == nil || s.view == nil {
		return
	}
	v := s.view
	v.sync.SetText("TCP sync: " + s.status)
	message := s.message
	if s.snapshotError != "" && !s.busy {
		if message == "" {
			message = s.snapshotError
		} else {
			message += "\n" + s.snapshotError
		}
	} else if message == "" {
		switch {
		case s.snapshot != nil:
			message = "Loading library..."
		case s.loaded && len(s.items) == 0:
			message = "Your library is empty. Add a manga from Details."
		}
	}
	v.message.SetText(message)

	row, _ := v.table.GetSelection()
	var selected string
	if row > 0 && row <= len(v.visible) {
		selected = v.visible[row-1]
	}
	v.visible = v.visible[:0]
	v.table.Clear()
	for col, heading := range []string{"Title", "Status", "Chapter", "Total", "Version"} {
		v.table.SetCell(0, col, tview.NewTableCell(heading).SetSelectable(false))
	}
	target := min(max(row, 1), max(len(s.items), 1))
	for i, item := range s.items {
		v.visible = append(v.visible, item.MangaID)
		if item.MangaID == selected {
			target = i + 1
		}
		row := i + 1
		v.table.SetCell(row, 0, tview.NewTableCell(tview.Escape(item.Title)).SetExpansion(1)).
			SetCellSimple(row, 1, item.Status).
			SetCellSimple(row, 2, strconv.FormatInt(item.Chapter, 10)).
			SetCellSimple(row, 3, strconv.FormatInt(item.TotalChapters, 10)).
			SetCellSimple(row, 4, strconv.FormatInt(item.Version, 10))
	}
	v.table.Select(target, 0)
}

func (a *App) libraryKey(event *tcell.EventKey) *tcell.EventKey {
	s := a.personal
	if event.Key() == tcell.KeyEscape {
		a.Navigate("main")
		a.ui.SetFocus(a.main.Form)
		return nil
	}
	if event.Key() != tcell.KeyRune {
		return event
	}
	if event.Rune() == 'r' {
		if s.retry != nil && !s.busy {
			s.retry()
		} else {
			s.message = ""
			a.refreshLibrary(s)
			a.renderLibrary()
		}
		return nil
	}
	row, _ := s.view.table.GetSelection()
	if row < 1 || row > len(s.items) || s.busy {
		return event
	}
	item := s.items[row-1]
	switch event.Rune() {
	case '+', '=':
		a.changeChapter(item, item.Chapter+1)
	case '-':
		a.changeChapter(item, item.Chapter-1)
	case 'c':
		a.editChapter(item)
	case 'd':
		a.confirmLibraryDelete(item)
	case 's':
		a.chooseLibraryStatus(item)
	default:
		return event
	}
	return nil
}

func (a *App) dismissLibraryDialog() {
	a.pages.RemovePage("library-dialog")
	a.Navigate("library")
	a.ui.SetFocus(a.personal.view.table)
}

func (a *App) editChapter(item client.LibraryItem) {
	form := tview.NewForm()
	message := tview.NewTextView()
	form.AddInputField("Chapter", strconv.FormatInt(item.Chapter, 10), 12, nil, nil)
	save := func() {
		text := form.GetFormItem(0).(*tview.InputField).GetText()
		chapter, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		if err != nil || chapter < 0 || chapter > item.TotalChapters {
			message.SetText(fmt.Sprintf("Enter a whole chapter number between 0 and %d.", item.TotalChapters))
			return
		}
		a.dismissLibraryDialog()
		a.changeChapter(item, chapter)
	}
	form.AddButton("Save", save).AddButton("Cancel", a.dismissLibraryDialog)
	form.SetCancelFunc(a.dismissLibraryDialog)
	flex := tview.NewFlex().SetDirection(tview.FlexRow).AddItem(form, 7, 0, true).AddItem(message, 2, 0, false)
	flex.SetBorder(true).SetTitle(" Set Chapter ")
	a.pages.AddPage("library-dialog", flex, true, false)
	a.Navigate("library-dialog")
	a.ui.SetFocus(form)
}

func (a *App) chooseLibraryStatus(item client.LibraryItem) {
	buttons := append([]string{"Cancel"}, readingStatuses...)
	dialog := tview.NewModal().SetText("Choose a personal reading status.").AddButtons(buttons).
		SetDoneFunc(func(index int, label string) {
			a.dismissLibraryDialog()
			if index > 0 {
				a.changeLibraryStatus(item, label)
			}
		})
	a.pages.AddPage("library-dialog", dialog, true, false)
	a.Navigate("library-dialog")
	a.ui.SetFocus(dialog)
}

func (a *App) confirmLibraryDelete(item client.LibraryItem) {
	dialog := tview.NewModal().SetText("Remove " + tview.Escape(item.Title) + " and its reading progress?").
		AddButtons([]string{"Cancel", "Remove"}).SetDoneFunc(func(index int, _ string) {
		a.dismissLibraryDialog()
		if index == 1 {
			a.removeLibraryItem(item)
		}
	})
	a.pages.AddPage("library-dialog", dialog, true, false)
	a.Navigate("library-dialog")
	a.ui.SetFocus(dialog)
}

func (a *App) changeChapter(item client.LibraryItem, chapter int64) {
	s := a.personal
	if chapter < 0 || chapter > item.TotalChapters {
		s.message = fmt.Sprintf("Chapter must be between 0 and %d.", item.TotalChapters)
		a.renderLibrary()
		return
	}
	beginLibraryWrite(a, s)
	runLibrary(a, s, s.ctx, func(ctx context.Context) (client.ReadingProgress, error) {
		return a.api.UpdateProgress(ctx, item.ReadingProgress, chapter)
	}, func(progress client.ReadingProgress, err error) {
		s.busy = false
		var apiErr *client.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict {
			if apiErr.Current == nil || !mergeProgress(s.items, *apiErr.Current) {
				a.invalidateLibrary(s)
			}
			s.message = "Progress conflict. Review the current entry before trying again."
		} else if err != nil {
			a.libraryWriteError(s, err, func() { a.changeChapter(item, chapter) })
		} else {
			if !mergeProgress(s.items, progress) {
				a.invalidateLibrary(s)
			}
			s.message = fmt.Sprintf("Saved chapter %d (version %d).", progress.Chapter, progress.Version)
		}
		a.renderLibrary()
	})
}

func (a *App) changeLibraryStatus(item client.LibraryItem, status string) {
	s := a.personal
	beginLibraryWrite(a, s)
	runLibrary(a, s, s.ctx, func(ctx context.Context) (client.PersonalEntry, error) {
		return a.api.UpdateStatus(ctx, item.ReadingProgress, status)
	}, func(entry client.PersonalEntry, err error) {
		s.busy = false
		if err != nil {
			a.libraryWriteError(s, err, func() { a.changeLibraryStatus(item, status) })
		} else {
			for i := range s.items {
				if entry.EntryID == s.items[i].EntryID {
					s.items[i].Status = entry.Status
				}
			}
			mergeProgress(s.items, entry.ReadingProgress)
			a.invalidateLibrary(s)
			s.message = "Reading status saved."
		}
		a.renderLibrary()
	})
}

func (a *App) removeLibraryItem(item client.LibraryItem) {
	s := a.personal
	beginLibraryWrite(a, s)
	runLibrary(a, s, s.ctx, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, a.api.RemoveFromLibrary(ctx, item.ReadingProgress)
	}, func(_ struct{}, err error) {
		s.busy = false
		if err != nil {
			a.libraryWriteError(s, err, func() { a.removeLibraryItem(item) })
		} else {
			for i := range s.items {
				if s.items[i].EntryID == item.EntryID {
					s.items = append(s.items[:i], s.items[i+1:]...)
					break
				}
			}
			a.invalidateLibrary(s)
			s.message = "Manga removed."
		}
		a.renderLibrary()
	})
}

func (a *App) addFromDetails() {
	d, s := a.details, a.personal
	if !d.loaded || s.busy {
		return
	}
	beginLibraryWrite(a, s)
	d.Add.SetDisabled(true)
	d.addFailed = false
	d.Message.SetText("Adding to your library...")
	runLibrary(a, s, s.ctx, func(ctx context.Context) (client.LibraryItem, error) {
		return a.api.AddToLibrary(ctx, d.id, "plan_to_read")
	}, func(_ client.LibraryItem, err error) {
		s.busy = false
		s.message = ""
		if err == nil {
			a.invalidateLibrary(s)
		}
		a.renderLibrary()
		if a.details != d {
			return
		}
		d.Add.SetDisabled(false)
		if err == nil {
			d.Message.SetText("Added to My Library as plan_to_read.")
			return
		}
		d.addFailed = retryableLibraryError(err)
		message := err.Error()
		if d.addFailed {
			message += " Press r to retry."
		}
		d.Message.SetText(message)
	})
}

func (a *App) invalidateLibrary(s *librarySession) {
	if s.snapshot != nil {
		s.refreshAgain = true
	} else {
		a.refreshLibrary(s)
	}
}

func beginLibraryWrite(a *App, s *librarySession) {
	s.busy = true
	s.retry = nil
	s.message = "Saving..."
	a.renderLibrary()
}

func (a *App) libraryWriteError(s *librarySession, err error, retry func()) {
	s.message = err.Error()
	if retryableLibraryError(err) {
		s.retry = retry
		s.message += " Press r to retry."
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.StatusCode == http.StatusConflict) {
		a.invalidateLibrary(s)
	}
}

func retryableLibraryError(err error) bool {
	var apiErr *client.APIError
	var netErr net.Error
	return errors.As(err, &netErr) || (errors.As(err, &apiErr) && apiErr.StatusCode >= http.StatusInternalServerError)
}
