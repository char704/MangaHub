package tcpsync

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/ThanhThien334/MangaHub/internal/client"
	"github.com/ThanhThien334/MangaHub/internal/db"
	"github.com/ThanhThien334/MangaHub/internal/httpapi"
	"github.com/ThanhThien334/MangaHub/proto/catalogpb"
	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"
)

type bridgeCatalog struct{ catalogpb.CatalogClient }

func (bridgeCatalog) GetManga(_ context.Context, request *catalogpb.GetMangaRequest, _ ...grpc.CallOption) (*catalogpb.Manga, error) {
	return &catalogpb.Manga{Id: request.Id, Title: "Lanterns", TotalChapters: 42}, nil
}

func TestHTTPCommitBridgesToTCPWithValidatedOrigin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "bridge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	alice, err := store.CreateUser(ctx, "alice", "", "test-hash")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := store.CreateUser(ctx, "bob", "", "test-hash")
	if err != nil {
		t.Fatal(err)
	}
	hub, address, _ := testHub(t, "127.0.0.1:0")
	server := httptest.NewServer(httpapi.NewRouterWithNotifier(store, testSecret, bridgeCatalog{}, hub))
	t.Cleanup(server.Close)
	token := testToken(t, alice.ID)
	api := client.NewAPIClient(server.URL)
	api.SetToken(token)
	item, err := api.AddToLibrary(ctx, "manga-001", "reading")
	if err != nil {
		t.Fatal(err)
	}
	a, ar, ack := testAuthenticate(t, address, token)
	a2, ar2, _ := testAuthenticate(t, address, token)
	b, br, bobSession := testAuthenticate(t, address, testToken(t, bob.ID))
	api.SetSyncSession(token, ack.SessionID)
	saved, err := api.UpdateProgress(ctx, item.ReadingProgress, 4)
	if err != nil {
		t.Fatal(err)
	}
	got := testRead(t, ar2, "progress_updated")
	if got.Payload == nil || got.Payload.EntryID != saved.EntryID || got.Payload.Version != saved.Version || got.Payload.Chapter != 4 {
		t.Fatalf("event did not carry committed progress: %+v", got.Payload)
	}
	testPing(t, a, ar)
	testPing(t, b, br)
	api.SetSyncSession(token, bobSession.SessionID)
	if _, err := api.UpdateProgress(ctx, saved, 5); err != nil {
		t.Fatal(err)
	}
	testRead(t, ar, "progress_updated")
	testRead(t, ar2, "progress_updated")
	testPing(t, b, br)
	if _, err := api.UpdateProgress(ctx, item.ReadingProgress, 6); err == nil {
		t.Fatal("stale version was accepted")
	}
	testPing(t, a, ar)
	testPing(t, a2, ar2)
	testPing(t, b, br)
}

func TestTCPRepeatedSessionsReleaseConnections(t *testing.T) {
	hub, address, _ := testHub(t, "127.0.0.1:0")
	token := testToken(t, "alice")
	for range 5 {
		ctx, cancel := context.WithCancel(context.Background())
		updates := make(chan ClientUpdate, 16)
		done := make(chan struct{})
		go func() {
			defer close(done)
			RunClient(ctx, address, token, func(update ClientUpdate) { updates <- update })
		}()
		deadline := time.After(3 * time.Second)
		for connected := false; !connected; {
			select {
			case update := <-updates:
				connected = update.Status == Connected
			case <-deadline:
				cancel()
				t.Fatal("client did not connect")
			}
		}
		cancel()
		select {
		case <-done:
		case <-deadline:
			t.Fatal("client goroutine did not stop")
		}
		for {
			hub.mu.Lock()
			remaining := len(hub.conns)
			hub.mu.Unlock()
			if remaining == 0 {
				break
			}
			select {
			case <-deadline:
				t.Fatalf("session leaked %d connections", remaining)
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
}
