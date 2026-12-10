package tui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/ThanhThien334/MangaHub/internal/client"
	"github.com/ThanhThien334/MangaHub/internal/tui/screens"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

const mangaPageSize = 20

type mangaBrowser struct {
	*screens.MangaBrowser
	search       client.MangaSearch
	page         client.MangaPage
	searchCancel context.CancelFunc
	genresCancel context.CancelFunc
	genresReady  bool
	genresFailed bool
	searchFailed bool
}

type mangaDetails struct {
	*screens.MangaDetails
	id        string
	cancel    context.CancelFunc
	failed    bool
	returnTo  string
	loaded    bool
	addFailed bool
}

func (a *App) openBrowser() {
	b := &mangaBrowser{MangaBrowser: screens.NewMangaBrowser(a.status)}
	a.browser = b
	b.Query.SetChangedFunc(func(string) {
		cancelRequest(&b.searchCancel)
		b.search = client.MangaSearch{}
		b.page = client.MangaPage{}
		b.searchFailed = false
		b.SetResults(nil)
		b.Message.SetText("Enter a title or part of a title, then press Enter.")
	})
	b.Query.SetDoneFunc(func(key tcell.Key) {
		if key == tcell.KeyEnter {
			a.submitSearch()
		}
	})
	b.Results.SetSelectedFunc(func(row, _ int) {
		if row > 0 && row <= len(b.page.Items) {
			a.openDetails(b.page.Items[row-1].ID)
		}
	})
	a.pages.AddPage("browser", b, true, false)
	a.Navigate("browser")
	a.ui.SetFocus(b.Query)
	a.loadGenres()
}

func (a *App) loadGenres() {
	b := a.browser
	b.genresFailed = false
	b.Genre.SetLabel("Genre (loading): ")
	runCatalog(a, &b.genresCancel, a.api.ListGenres, func(genres []string, err error) {
		if err != nil {
			b.genresFailed = true
			b.Genre.SetLabel("Genre unavailable (focus Genre and press r): ")
			return
		}
		b.genresReady = true
		b.Genre.SetLabel("Genre: ").SetOptions(append([]string{"All genres"}, genres...), nil).SetCurrentOption(0)
		b.Genre.SetDisabled(false)
		b.Genre.SetSelectedFunc(func(_ string, _ int) {
			if b.search.Query != "" {
				a.submitSearch()
			}
		})
	})
}

func (a *App) submitSearch() {
	b := a.browser
	query := strings.TrimSpace(b.Query.GetText())
	if query == "" {
		b.Message.SetText("Enter a title or part of a title before searching.")
		a.ui.SetFocus(b.Query)
		return
	}
	index, genre := b.Genre.GetCurrentOption()
	if index <= 0 {
		genre = ""
	}
	a.searchManga(client.MangaSearch{Query: query, Genre: genre, Limit: mangaPageSize})
}

func (a *App) searchManga(search client.MangaSearch) {
	b := a.browser
	b.search = search
	b.searchFailed = false
	b.page = client.MangaPage{}
	b.SetResults(nil)
	b.Message.SetText("Searching manga...")
	a.ui.SetFocus(b.Results)
	runCatalog(a, &b.searchCancel, func(ctx context.Context) (client.MangaPage, error) {
		return a.api.SearchManga(ctx, search)
	}, func(page client.MangaPage, err error) {
		if err != nil {
			b.searchFailed = true
			b.Message.SetText(catalogError(err) + " Press r to retry.")
			return
		}
		b.page = page
		b.SetResults(page.Items)
		if len(page.Items) == 0 {
			b.Message.SetText("No manga matched this search.")
			return
		}
		b.Message.SetText(fmt.Sprintf("Showing %d–%d of %d matches", page.Offset+1, page.Offset+len(page.Items), page.Total))
	})
}

func (a *App) turnMangaPage(direction int) {
	b := a.browser
	if b.search.Query == "" || b.searchCancel != nil || b.searchFailed {
		return
	}
	search := b.search
	search.Offset += direction * search.Limit
	if search.Offset >= 0 && (direction < 0 || search.Offset < b.page.Total) {
		a.searchManga(search)
	}
}

func (a *App) openDetails(id string) {
	d := &mangaDetails{MangaDetails: screens.NewMangaDetails(a.status), id: id, returnTo: a.current}
	a.details = d
	if a.browser != nil {
		cancelRequest(&a.browser.genresCancel)
	}
	d.Add.SetSelectedFunc(a.addFromDetails)
	a.pages.AddPage("details", d, true, false)
	a.Navigate("details")
	a.ui.SetFocus(d.Body)
	a.loadDetails()
}

func (a *App) loadDetails() {
	d := a.details
	d.failed = false
	d.loaded = false
	d.Add.SetDisabled(true)
	d.Body.SetText("Loading manga details...").ScrollToBeginning()
	runCatalog(a, &d.cancel, func(ctx context.Context) (client.Manga, error) {
		return a.api.GetManga(ctx, d.id)
	}, func(manga client.Manga, err error) {
		if err != nil {
			d.failed = true
			d.Body.SetText(catalogError(err) + " Press r to retry.")
			return
		}
		d.SetManga(manga)
		d.loaded = true
		d.Add.SetDisabled(false)
	})
}

func (a *App) closeDetails() {
	if a.details != nil {
		cancelRequest(&a.details.cancel)
		a.pages.RemovePage("details")
		a.details = nil
	}
}

func (a *App) closeBrowser() {
	a.closeDetails()
	if a.browser != nil {
		cancelRequest(&a.browser.searchCancel)
		cancelRequest(&a.browser.genresCancel)
		a.pages.RemovePage("browser")
		a.browser = nil
	}
}

func (a *App) catalogKey(event *tcell.EventKey) *tcell.EventKey {
	switch a.current {
	case "browser":
		b := a.browser
		if b.Genre.IsOpen() {
			return event
		}
		switch event.Key() {
		case tcell.KeyEscape:
			a.closeBrowser()
			a.Navigate("main")
			a.ui.SetFocus(a.main.Form)
		case tcell.KeyTab, tcell.KeyBacktab:
			a.moveBrowserFocus(event.Key() == tcell.KeyBacktab)
		case tcell.KeyCtrlN:
			a.turnMangaPage(1)
		case tcell.KeyCtrlP:
			a.turnMangaPage(-1)
		case tcell.KeyRune:
			if event.Rune() != 'r' || b.Query.HasFocus() {
				return event
			}
			if b.genresFailed && b.Genre.HasFocus() {
				a.loadGenres()
			} else if b.searchFailed {
				a.searchManga(b.search)
			}
		default:
			return event
		}
		return nil
	case "details":
		switch {
		case event.Key() == tcell.KeyRune && event.Rune() == 'f' && a.details.loaded && a.notifications != nil:
			a.setNotificationIntent(true, a.details.id)
			a.openNotifications()
			return nil
		case event.Key() == tcell.KeyEscape:
			returnTo := a.details.returnTo
			a.closeDetails()
			if returnTo == "library" {
				a.Navigate("library")
				a.ui.SetFocus(a.personal.view.table)
				return nil
			}
			a.Navigate("browser")
			a.ui.SetFocus(a.browser.Results)
			if !a.browser.genresReady && !a.browser.genresFailed {
				a.loadGenres()
			}
			return nil
		case event.Key() == tcell.KeyRune && event.Rune() == 'r' && a.details.failed:
			a.loadDetails()
			return nil
		case event.Key() == tcell.KeyRune && event.Rune() == 'r' && a.details.addFailed:
			a.addFromDetails()
			return nil
		case event.Key() == tcell.KeyRune && event.Rune() == 'a':
			a.addFromDetails()
			return nil
		case event.Key() == tcell.KeyTab || event.Key() == tcell.KeyBacktab:
			if a.details.Add.HasFocus() {
				a.ui.SetFocus(a.details.Body)
			} else if a.details.loaded {
				a.ui.SetFocus(a.details.Add)
			}
			return nil
		}
	}
	return event
}

func (a *App) moveBrowserFocus(backward bool) {
	b := a.browser
	items := []tview.Primitive{b.Query, b.Genre, b.Results}
	step := 1
	if backward {
		step = len(items) - 1
	}
	for i, item := range items {
		if item.HasFocus() {
			a.ui.SetFocus(items[(i+step)%len(items)])
			return
		}
	}
	a.ui.SetFocus(b.Query)
}

func cancelRequest(cancel *context.CancelFunc) {
	if *cancel != nil {
		(*cancel)()
		*cancel = nil
	}
}

func runCatalog[T any](a *App, active *context.CancelFunc, fetch func(context.Context) (T, error), show func(T, error)) {
	cancelRequest(active)
	ctx, cancel := context.WithCancel(a.requestContext())
	*active = cancel
	go func() {
		result, err := fetch(ctx)
		a.Do(func() {
			if ctx.Err() != nil {
				return
			}
			cancelRequest(active)
			var apiErr *client.APIError
			if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnauthorized {
				a.logout()
				a.login.SetMessage("Your session expired. Please log in again.", true)
				return
			}
			show(result, err)
		})
	}()
}

func catalogError(err error) string {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusBadRequest:
			return "Invalid request: " + apiErr.Error()
		case http.StatusNotFound:
			return "Manga not found."
		case http.StatusServiceUnavailable:
			return "Catalog temporarily unavailable."
		default:
			return "Catalog request failed: " + apiErr.Error()
		}
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) {
		return "Connection error. Check that the API is running."
	}
	return "Could not read the catalog response."
}
