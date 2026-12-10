package tui

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThanhThien334/MangaHub/internal/client"
	"github.com/ThanhThien334/MangaHub/internal/db"
	"github.com/ThanhThien334/MangaHub/internal/httpapi"
	"github.com/ThanhThien334/MangaHub/internal/library"
	"github.com/ThanhThien334/MangaHub/internal/tcpsync"
	"github.com/ThanhThien334/MangaHub/proto/catalogpb"
	"github.com/gdamore/tcell/v2"
	"github.com/gin-gonic/gin"
	"github.com/rivo/tview"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc"
)

const syncTestSecret = "local-library-sync-test"
const syncTestPassword = "disposable-sync-password"

func TestLibraryEventVersionAndLifetime(t *testing.T) {
	items := []client.LibraryItem{{PersonalEntry: client.PersonalEntry{
		ReadingProgress: client.ReadingProgress{MangaID: "manga-001", EntryID: "current", Chapter: 4, Version: 3},
	}, Title: "Lanterns", TotalChapters: 42}}
	send := func(id string, chapter, version int64) bool {
		return applyLibraryEvent(items, tcpsync.Message{Type: "progress_updated", Payload: &library.ProgressEvent{
			MangaID: "manga-001", EntryID: id, Chapter: chapter, Version: version,
		}})
	}
	if !send("current", 7, 4) || !send("current", 0, 4) || !send("current", 0, 2) ||
		send("previous", 42, 99) || items[0].Chapter != 7 || items[0].Version != 4 || items[0].Title != "Lanterns" || items[0].TotalChapters != 42 {
		t.Fatalf("event reconciliation changed current identity or metadata: %+v", items)
	}
}

type syncCatalog struct{ catalogpb.CatalogClient }

func (syncCatalog) GetManga(_ context.Context, request *catalogpb.GetMangaRequest, _ ...grpc.CallOption) (*catalogpb.Manga, error) {
	return &catalogpb.Manga{Id: request.Id, Title: "Lanterns Beyond the Vale", TotalChapters: 42}, nil
}

func (c syncCatalog) SearchManga(ctx context.Context, _ *catalogpb.SearchMangaRequest, _ ...grpc.CallOption) (*catalogpb.SearchMangaResponse, error) {
	manga, err := c.GetManga(ctx, &catalogpb.GetMangaRequest{Id: "manga-001"})
	return &catalogpb.SearchMangaResponse{Mangas: []*catalogpb.Manga{manga}, Total: 1}, err
}

type syncTestNotifier struct{ hub atomic.Pointer[tcpsync.Hub] }

func (n *syncTestNotifier) ProgressUpdated(ctx context.Context, userID string, event library.ProgressEvent) {
	n.hub.Load().ProgressUpdated(ctx, userID, event)
}

func (n *syncTestNotifier) LibraryChanged(ctx context.Context, userID string) {
	n.hub.Load().LibraryChanged(ctx, userID)
}

func TestLibraryTUISessionsSynchronize(t *testing.T) {
	notifier := &syncTestNotifier{}
	address, _ := startSyncTestHub(t, notifier, "127.0.0.1:0")
	server := httptest.NewServer(newSyncTestRouter(t, notifier))
	t.Cleanup(server.Close)
	a, aScreen := loginSyncTestTUI(t, server.URL, address, "alice")
	b, bScreen := loginSyncTestTUI(t, server.URL, address, "alice")
	other, _ := loginSyncTestTUI(t, server.URL, address, "bob")

	postMangaKey(t, aScreen, tcell.KeyEnter, 0)
	assertUIEventually(t, a, func() bool { return a.current == "browser" })
	runOnMangaUI(t, a, func() bool {
		a.browser.Query.SetText("Lanterns")
		return true
	})
	postMangaKey(t, aScreen, tcell.KeyEnter, 0)
	assertUIEventually(t, a, func() bool { return len(a.browser.page.Items) == 1 })
	postMangaKey(t, aScreen, tcell.KeyEnter, 0)
	assertUIEventually(t, a, func() bool { return a.current == "details" && a.details.loaded })
	postMangaKey(t, aScreen, tcell.KeyRune, 'a')
	assertUIEventually(t, a, func() bool { return strings.Contains(a.details.Message.GetText(true), "Added") })
	expectLibrary(t, b, 0, 1, "plan_to_read")
	postMangaKey(t, aScreen, tcell.KeyRune, 'a')
	assertUIEventually(t, a, func() bool { return strings.Contains(a.details.Message.GetText(true), "already exists") })
	postMangaKey(t, aScreen, tcell.KeyEscape, 0)
	assertUIEventually(t, a, func() bool { return a.current == "browser" })
	postMangaKey(t, aScreen, tcell.KeyEscape, 0)
	assertUIEventually(t, a, func() bool { return a.current == "main" })
	openSyncTestLibrary(t, a, aScreen)
	openSyncTestLibrary(t, b, bScreen)
	expectLibrary(t, a, 0, 1, "plan_to_read")

	var old client.LibraryItem
	runOnMangaUI(t, a, func() bool {
		old = a.personal.items[0]
		return true
	})
	postMangaKey(t, aScreen, tcell.KeyRune, 's')
	assertUIEventually(t, a, func() bool { return a.current == "library-dialog" })
	postMangaKey(t, aScreen, tcell.KeyTab, 0)
	postMangaKey(t, aScreen, tcell.KeyTab, 0)
	postMangaKey(t, aScreen, tcell.KeyEnter, 0)
	expectLibrary(t, a, 0, 1, "reading")
	expectLibrary(t, b, 0, 1, "reading")
	postMangaKey(t, aScreen, tcell.KeyRune, '+')
	expectLibrary(t, a, 1, 2, "reading")
	expectLibrary(t, b, 1, 2, "reading")
	postMangaKey(t, bScreen, tcell.KeyRune, '-')
	expectLibrary(t, a, 0, 3, "reading")

	runOnMangaUI(t, a, func() bool {
		a.changeChapter(old, 9)
		return true
	})
	assertUIEventually(t, a, func() bool { return strings.Contains(a.personal.message, "Progress conflict") })
	expectLibrary(t, a, 0, 3, "reading")
	if !runOnMangaUI(t, other, func() bool { return len(other.personal.items) == 0 }) {
		t.Fatal("other user's library changed")
	}

	postMangaKey(t, aScreen, tcell.KeyRune, 'c')
	assertUIEventually(t, a, func() bool { return a.current == "library-dialog" })
	runOnMangaUI(t, a, func() bool {
		_, page := a.pages.GetFrontPage()
		page.(*tview.Flex).GetItem(0).(*tview.Form).GetFormItem(0).(*tview.InputField).SetText("12")
		return true
	})
	postMangaKey(t, aScreen, tcell.KeyTab, 0)
	postMangaKey(t, aScreen, tcell.KeyEnter, 0)
	expectLibrary(t, b, 12, 4, "reading")
	for _, version := range []int64{3, 4} {
		notifier.hub.Load().ProgressUpdated(context.Background(), "alice", library.ProgressEvent{
			MangaID: old.MangaID, EntryID: old.EntryID, Chapter: 2, Version: version,
		})
	}
	postMangaKey(t, aScreen, tcell.KeyEnter, 0)
	assertUIEventually(t, a, func() bool { return a.current == "details" && a.details.loaded })
	postMangaKey(t, aScreen, tcell.KeyEscape, 0)
	assertUIEventually(t, a, func() bool { return a.current == "library" })
	expectLibrary(t, a, 12, 4, "reading")
	postMangaKey(t, aScreen, tcell.KeyRune, 'd')
	assertUIEventually(t, a, func() bool { return a.current == "library-dialog" })
	postMangaKey(t, aScreen, tcell.KeyEnter, 0)
	assertUIEventually(t, a, func() bool { return a.current == "library" })
	expectLibrary(t, a, 12, 4, "reading")
	postMangaKey(t, aScreen, tcell.KeyRune, 'd')
	assertUIEventually(t, a, func() bool { return a.current == "library-dialog" })
	postMangaKey(t, aScreen, tcell.KeyTab, 0)
	postMangaKey(t, aScreen, tcell.KeyEnter, 0)
	assertUIEventually(t, b, func() bool { return len(b.personal.items) == 0 })
	api := syncTestAPI(t, server.URL, "alice")
	newItem, err := api.AddToLibrary(context.Background(), old.MangaID, "dropped")
	if err != nil || newItem.EntryID == old.EntryID {
		t.Fatalf("re-add: %+v, %v", newItem, err)
	}
	expectLibrary(t, b, 0, 1, "dropped")
	notifier.hub.Load().ProgressUpdated(context.Background(), "alice", library.ProgressEvent{
		MangaID: old.MangaID, EntryID: old.EntryID, Chapter: 40, Version: 99,
	})
	expectLibrary(t, b, 0, 1, "dropped")
}

func TestLibraryReconnectBuffersProgressDuringSnapshot(t *testing.T) {
	notifier := &syncTestNotifier{}
	address, stop := startSyncTestHub(t, notifier, "127.0.0.1:0")
	router := newSyncTestRouter(t, notifier)
	var gate atomic.Bool
	captured := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/api/library" && gate.CompareAndSwap(true, false) {
			snapshot := httptest.NewRecorder()
			router.ServeHTTP(snapshot, r)
			captured <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(snapshot.Code)
			_, _ = w.Write(snapshot.Body.Bytes())
			return
		}
		router.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	api := syncTestAPI(t, server.URL, "alice")
	item, err := api.AddToLibrary(context.Background(), "manga-001", "reading")
	if err != nil {
		t.Fatal(err)
	}
	app, _ := loginSyncTestTUI(t, server.URL, address, "alice")
	expectLibrary(t, app, 0, 1, "reading")
	stop()
	assertUIEventually(t, app, func() bool { return app.personal.status == tcpsync.Reconnecting })
	saved, err := api.UpdateProgress(context.Background(), item.ReadingProgress, 2)
	if err != nil {
		t.Fatal(err)
	}
	gate.Store(true)
	startSyncTestHub(t, notifier, address)
	select {
	case <-captured:
	case <-time.After(5 * time.Second):
		t.Fatal("reconnect did not request a snapshot")
	}
	if _, err := api.UpdateProgress(context.Background(), saved, 7); err != nil {
		t.Fatal(err)
	}
	assertUIEventually(t, app, func() bool {
		return app.personal.snapshot != nil && len(app.personal.buffer) > 0 && app.personal.items[0].Version == 1
	})
	close(release)
	expectLibrary(t, app, 7, 3, "reading")
}

func TestLibraryTUILogoutCyclesCancelSession(t *testing.T) {
	notifier := &syncTestNotifier{}
	address, _ := startSyncTestHub(t, notifier, "127.0.0.1:0")
	server := httptest.NewServer(newSyncTestRouter(t, notifier))
	t.Cleanup(server.Close)
	app, screen := loginSyncTestTUI(t, server.URL, address, "alice")
	for cycle := range 3 {
		var previous context.Context
		runOnMangaUI(t, app, func() bool {
			previous = app.personal.ctx
			app.ui.SetFocus(app.main.Form.GetButton(3))
			return true
		})
		postMangaKey(t, screen, tcell.KeyEnter, 0)
		assertUIEventually(t, app, func() bool {
			return app.current == "login" && app.personal == nil && app.state.Token == "" && previous.Err() != nil
		})
		if cycle < 2 {
			signInSyncTestTUI(t, app, screen, "alice")
		}
	}
}

func startSyncTestHub(t *testing.T, notifier *syncTestNotifier, address string) (string, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	hub := tcpsync.NewHub(syncTestSecret)
	notifier.hub.Store(hub)
	done := make(chan error, 1)
	go func() {
		if err := hub.Serve(ctx, listener); err != nil {
			t.Error(err)
		}
		close(done)
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("TCP hub did not stop")
		}
	}
	t.Cleanup(stop)
	return listener.Addr().String(), stop
}

func newSyncTestRouter(t *testing.T, notifier *syncTestNotifier) http.Handler {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store, err := db.Open(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	// Keep the UI synchronization deadline independent of production bcrypt cost under -race.
	hash, err := bcrypt.GenerateFromPassword([]byte(syncTestPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"alice", "bob"} {
		if _, err := store.CreateUser(context.Background(), user, "", string(hash)); err != nil {
			t.Fatal(err)
		}
	}
	return httpapi.NewRouterWithNotifier(store, syncTestSecret, syncCatalog{}, notifier)
}

func syncTestAPI(t *testing.T, url, user string) *client.APIClient {
	t.Helper()
	api := client.NewAPIClient(url)
	if _, err := api.Login(context.Background(), user, syncTestPassword); err != nil {
		t.Fatal(err)
	}
	return api
}

func loginSyncTestTUI(t *testing.T, url, address, user string) (*App, tcell.SimulationScreen) {
	t.Helper()
	return loginNetworkTestTUI(t, url, address, "", user)
}

func loginNetworkTestTUI(t *testing.T, url, tcpAddr, udpAddr, user string) (*App, tcell.SimulationScreen) {
	t.Helper()
	app := NewWithNetwork(client.NewAPIClient(url), tcpAddr, udpAddr)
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
	signInSyncTestTUI(t, app, screen, user)
	return app, screen
}

func signInSyncTestTUI(t *testing.T, app *App, screen tcell.Screen, user string) {
	t.Helper()
	runOnMangaUI(t, app, func() bool {
		app.login.Username.SetText(user)
		app.login.Password.SetText(syncTestPassword)
		app.ui.SetFocus(app.login.Form.GetButton(0))
		return true
	})
	postMangaKey(t, screen, tcell.KeyEnter, 0)
	assertUIEventually(t, app, func() bool {
		return app.current == "main" && app.personal.loaded && app.personal.status == tcpsync.Connected
	})
}

func openSyncTestLibrary(t *testing.T, app *App, screen tcell.Screen) {
	t.Helper()
	runOnMangaUI(t, app, func() bool {
		app.ui.SetFocus(app.main.Form.GetButton(1))
		return true
	})
	postMangaKey(t, screen, tcell.KeyEnter, 0)
	assertUIEventually(t, app, func() bool { return app.current == "library" })
}

func expectLibrary(t *testing.T, app *App, chapter, version int64, status string) {
	t.Helper()
	assertUIEventually(t, app, func() bool {
		if len(app.personal.items) != 1 {
			return false
		}
		item := app.personal.items[0]
		return item.MangaID == "manga-001" && item.Chapter == chapter && item.Version == version &&
			item.Status == status && item.Title == "Lanterns Beyond the Vale" && item.TotalChapters == 42
	})
}
