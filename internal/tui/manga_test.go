package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThanhThien334/MangaHub/internal/client"
	"github.com/gdamore/tcell/v2"
)

func TestCatalogTimeoutMessage(t *testing.T) {
	if got := catalogError(fmt.Errorf("catalog: %w", context.DeadlineExceeded)); !strings.Contains(got, "Connection error") {
		t.Fatalf("timeout message = %q", got)
	}
}

func TestMangaNavigationAndPagination(t *testing.T) {
	searches := make(chan client.MangaSearch, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
		case "/api/genres":
			fmt.Fprint(w, `{"genres":["Action","Fantasy","Romance","Slice of Life"]}`)
		case "/api/manga":
			q := r.URL.Query()
			offset, _ := strconv.Atoi(q.Get("offset"))
			limit, _ := strconv.Atoi(q.Get("limit"))
			searches <- client.MangaSearch{Query: q.Get("q"), Genre: q.Get("genre"), Limit: limit, Offset: offset}
			page := client.MangaPage{Limit: limit, Offset: offset, Total: 22}
			for n := offset; n < min(offset+limit, page.Total); n++ {
				id := fmt.Sprintf("manga-%03d", n+1)
				page.Items = append(page.Items, client.Manga{ID: id, Title: id, Genres: []string{"Fantasy"}})
			}
			json.NewEncoder(w).Encode(page)
		case "/api/manga/manga-022":
			fmt.Fprint(w, `{"id":"manga-022","title":"Paper Kingdom","author":"Mai","genres":["Fantasy"],"status":"ongoing","total_chapters":12,"description":"A folded city."}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	app, screen := runMangaTestUI(t, server.URL)
	assertUIEventually(t, app, func() bool { return app.browser.genresReady })
	postMangaKey(t, screen, tcell.KeyEnter, 0)
	assertUIEventually(t, app, func() bool { return strings.Contains(app.browser.Message.GetText(true), "before searching") })
	runOnMangaUI(t, app, func() bool {
		app.browser.Genre.SetCurrentOption(2)
		app.browser.Query.SetText("Kingdom")
		return true
	})
	if len(searches) != 0 {
		t.Fatal("editing or submitting a blank query sent a search")
	}
	postMangaKey(t, screen, tcell.KeyEnter, 0)
	requireMangaSearch(t, searches, client.MangaSearch{Query: "Kingdom", Genre: "Fantasy", Limit: 20})
	assertUIEventually(t, app, func() bool { return len(app.browser.page.Items) == 20 })
	postMangaKey(t, screen, tcell.KeyCtrlP, 0)
	postMangaKey(t, screen, tcell.KeyCtrlN, 0)
	requireMangaSearch(t, searches, client.MangaSearch{Query: "Kingdom", Genre: "Fantasy", Limit: 20, Offset: 20})
	assertUIEventually(t, app, func() bool {
		return len(app.browser.page.Items) == 2 && app.browser.page.Items[0].ID == "manga-021"
	})
	postMangaKey(t, screen, tcell.KeyCtrlN, 0)
	postMangaKey(t, screen, tcell.KeyDown, 0)
	postMangaKey(t, screen, tcell.KeyEnter, 0)
	assertUIEventually(t, app, func() bool {
		if app.current != "details" {
			return false
		}
		body := app.details.Body.GetText(true)
		for _, field := range []string{"Title: Paper Kingdom", "Author: Mai", "Genres: Fantasy", "Status: ongoing", "Total chapters: 12", "Description:\nA folded city."} {
			if !strings.Contains(body, field) {
				return false
			}
		}
		return true
	})
	postMangaKey(t, screen, tcell.KeyEscape, 0)
	assertUIEventually(t, app, func() bool {
		b := app.browser
		row, _ := b.Results.GetSelection()
		return app.current == "browser" && b.Query.GetText() == "Kingdom" && b.search.Genre == "Fantasy" &&
			b.search.Offset == 20 && row == 2 && b.Results.HasFocus()
	})
	if len(searches) != 0 {
		t.Fatal("next at the last page or return from details sent a search")
	}
	runOnMangaUI(t, app, func() bool {
		app.browser.Genre.SetCurrentOption(3)
		return true
	})
	requireMangaSearch(t, searches, client.MangaSearch{Query: "Kingdom", Genre: "Romance", Limit: 20})
}

func TestMangaCanceledSearchRetryAndExpiredSession(t *testing.T) {
	oldStarted := make(chan struct{})
	oldCanceled := make(chan struct{})
	searches := make(chan client.MangaSearch, 4)
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
		case "/api/genres":
			fmt.Fprint(w, `{"genres":["Fantasy"]}`)
		case "/api/manga":
			q := r.URL.Query().Get("q")
			switch q {
			case "old":
				close(oldStarted)
				<-r.Context().Done()
				close(oldCanceled)
				fmt.Fprint(w, `{"items":[{"id":"stale"}],"total":1,"limit":20,"offset":0}`)
			case "new":
				limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
				offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
				searches <- client.MangaSearch{Query: q, Genre: r.URL.Query().Get("genre"), Limit: limit, Offset: offset}
				if attempts.Add(1) == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				fmt.Fprint(w, `{"items":[],"total":0,"limit":20,"offset":0}`)
			case "expired":
				w.WriteHeader(http.StatusUnauthorized)
			}
		}
	}))
	t.Cleanup(server.Close)
	app, screen := runMangaTestUI(t, server.URL)
	assertUIEventually(t, app, func() bool { return app.browser.genresReady })
	enterQuery := func(query string) {
		runOnMangaUI(t, app, func() bool {
			app.browser.Query.SetText(query)
			app.ui.SetFocus(app.browser.Query)
			return true
		})
		postMangaKey(t, screen, tcell.KeyEnter, 0)
	}
	enterQuery("old")
	select {
	case <-oldStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("first search did not reach server")
	}
	enterQuery("new")
	select {
	case <-oldCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("editing the query did not cancel the first search")
	}
	want := client.MangaSearch{Query: "new", Limit: 20}
	requireMangaSearch(t, searches, want)
	assertUIEventually(t, app, func() bool {
		return app.browser.searchFailed && strings.Contains(app.browser.Message.GetText(true), "temporarily unavailable")
	})
	postMangaKey(t, screen, tcell.KeyRune, 'r')
	requireMangaSearch(t, searches, want)
	assertUIEventually(t, app, func() bool {
		return app.browser.search.Query == "new" && len(app.browser.page.Items) == 0 &&
			app.browser.Message.GetText(true) == "No manga matched this search."
	})
	enterQuery("expired")
	assertUIEventually(t, app, func() bool {
		return app.current == "login" && app.state.Token == "" && app.browser == nil && app.details == nil &&
			strings.Contains(app.login.Message.GetText(true), "session expired")
	})
}

func runMangaTestUI(t *testing.T, url string) (*App, tcell.SimulationScreen) {
	t.Helper()
	app := New(client.NewAPIClient(url))
	screen := tcell.NewSimulationScreen("")
	app.ui.SetScreen(screen)
	done := make(chan error, 1)
	go func() { done <- app.Run() }()
	t.Cleanup(func() {
		postMangaKey(t, screen, tcell.KeyCtrlC, 0)
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("TUI did not stop")
		}
	})
	select {
	case <-app.ready:
	case <-time.After(3 * time.Second):
		t.Fatal("TUI did not start")
	}
	runOnMangaUI(t, app, func() bool {
		app.state = AppState{User: client.User{Username: "reader"}, Token: "test-token"}
		app.openMain()
		return true
	})
	postMangaKey(t, screen, tcell.KeyEnter, 0)
	assertUIEventually(t, app, func() bool { return app.current == "browser" })
	return app, screen
}

func runOnMangaUI(t *testing.T, app *App, check func() bool) bool {
	t.Helper()
	result := make(chan bool, 1)
	app.Do(func() { result <- check() })
	select {
	case ok := <-result:
		return ok
	case <-time.After(3 * time.Second):
		t.Fatal("TUI event loop did not answer")
		return false
	}
}

func assertUIEventually(t *testing.T, app *App, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if runOnMangaUI(t, app, check) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("TUI state did not match the expectation")
}

func postMangaKey(t *testing.T, screen tcell.Screen, key tcell.Key, value rune) {
	t.Helper()
	if err := screen.PostEvent(tcell.NewEventKey(key, value, tcell.ModNone)); err != nil {
		t.Fatal(err)
	}
}

func requireMangaSearch(t *testing.T, requests <-chan client.MangaSearch, want client.MangaSearch) {
	t.Helper()
	select {
	case got := <-requests:
		if got != want {
			t.Fatalf("search = %+v, want %+v", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("search did not reach server: %+v", want)
	}
}
