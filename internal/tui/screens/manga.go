package screens

import (
	"fmt"
	"strings"

	"github.com/ThanhThien334/MangaHub/internal/client"
	"github.com/rivo/tview"
)

type MangaBrowser struct {
	*tview.Flex
	Query   *tview.InputField
	Genre   *tview.DropDown
	Results *tview.Table
	Message *tview.TextView
}

func NewMangaBrowser(status *tview.TextView) *MangaBrowser {
	b := &MangaBrowser{
		Flex:    tview.NewFlex().SetDirection(tview.FlexRow),
		Query:   tview.NewInputField().SetLabel("Search: "),
		Genre:   tview.NewDropDown().SetLabel("Genre: ").SetOptions([]string{"All genres"}, nil).SetCurrentOption(0),
		Results: tview.NewTable().SetFixed(1, 0).SetSelectable(true, false),
		Message: tview.NewTextView().SetText("Enter a title or part of a title, then press Enter."),
	}
	b.Genre.SetDisabled(true)
	b.SetBorder(true).SetTitle(" Manga Browser ")
	b.AddItem(b.Query, 1, 0, true).
		AddItem(b.Genre, 1, 0, false).
		AddItem(b.Message, 2, 0, false).
		AddItem(b.Results, 0, 1, false).
		AddItem(tview.NewTextView().SetText("Tab: focus  Enter: search/open  Ctrl+N/P: next/prev  r: retry  Esc: back"), 2, 0, false).
		AddItem(status, 1, 0, false)
	b.SetResults(nil)
	return b
}

func (b *MangaBrowser) SetResults(items []client.Manga) {
	b.Results.Clear()
	for col, title := range []string{"Title", "Author", "Genres"} {
		b.Results.SetCell(0, col, tview.NewTableCell(title).SetSelectable(false))
	}
	for i, item := range items {
		b.Results.SetCell(i+1, 0, tview.NewTableCell(tview.Escape(item.Title)).SetExpansion(2))
		b.Results.SetCell(i+1, 1, tview.NewTableCell(tview.Escape(item.Author)).SetExpansion(1))
		b.Results.SetCell(i+1, 2, tview.NewTableCell(tview.Escape(strings.Join(item.Genres, ", "))).SetExpansion(1))
	}
	b.Results.ScrollToBeginning().Select(1, 0)
}

type MangaDetails struct {
	*tview.Flex
	Body *tview.TextView
}

func NewMangaDetails(status *tview.TextView) *MangaDetails {
	d := &MangaDetails{
		Flex: tview.NewFlex().SetDirection(tview.FlexRow),
		Body: tview.NewTextView().SetScrollable(true).SetWordWrap(true),
	}
	d.SetBorder(true).SetTitle(" Manga Details ")
	d.AddItem(d.Body, 0, 1, true).
		AddItem(tview.NewButton("Add to Library (Phase 4)").SetDisabled(true), 1, 0, false).
		AddItem(tview.NewTextView().SetText("Up/Down or PgUp/PgDn: scroll  r: retry  Esc: back"), 2, 0, false).
		AddItem(status, 1, 0, false)
	return d
}

func (d *MangaDetails) SetManga(manga client.Manga) {
	d.Body.SetText(fmt.Sprintf("Title: %s\nAuthor: %s\nGenres: %s\nStatus: %s\nTotal chapters: %d\n\nDescription:\n%s",
		manga.Title, manga.Author, strings.Join(manga.Genres, ", "), manga.Status, manga.TotalChapters, manga.Description)).
		ScrollToBeginning()
}
