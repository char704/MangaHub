package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/ThanhThien334/MangaHub/internal/auth"
	"github.com/ThanhThien334/MangaHub/internal/catalog"
	"github.com/ThanhThien334/MangaHub/internal/db"
	"github.com/ThanhThien334/MangaHub/internal/library"
	"github.com/ThanhThien334/MangaHub/internal/udpnotify"
	"github.com/ThanhThien334/MangaHub/proto/catalogpb"
	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type failingReleaseCatalog struct {
	catalogpb.CatalogClient
	mutationError error
	reads, writes int
}

func (c *failingReleaseCatalog) GetManga(context.Context, *catalogpb.GetMangaRequest, ...grpc.CallOption) (*catalogpb.Manga, error) {
	c.reads++
	return &catalogpb.Manga{Id: "manga-001", Title: "Lanterns"}, nil
}

func (c *failingReleaseCatalog) UpdateChapters(ctx context.Context, _ *catalogpb.UpdateChaptersRequest, _ ...grpc.CallOption) (*catalogpb.UpdateChaptersResponse, error) {
	c.writes++
	if c.mutationError == nil {
		<-ctx.Done()
		return nil, status.Error(codes.DeadlineExceeded, "test deadline")
	}
	return nil, c.mutationError
}

func TestReleaseFailureAndDisabledKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	token, err := auth.NewToken("reader", "reader", testJWTSecret)
	if err != nil {
		t.Fatal(err)
	}
	const testKey = "test-only-release-key"
	for _, tc := range []struct {
		name, key     string
		mutationError error
		code, calls   int
	}{
		{"disabled key", "", nil, http.StatusForbidden, 0},
		{"update failed", testKey, status.Error(codes.Internal, "test update failure"), http.StatusInternalServerError, 1},
		{"update deadline", testKey, nil, http.StatusServiceUnavailable, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := &failingReleaseCatalog{mutationError: tc.mutationError}
			router := NewRouterWithRelease(nil, testJWTSecret, catalog, library.NoopNotifier{}, tc.key, func(udpnotify.Alert) {
				t.Error("failed release published an alert")
			})
			request := httptest.NewRequest(http.MethodPost, "/api/admin/manga/manga-001/release", bytes.NewBufferString(`{"total_chapters":43}`))
			request.Header.Set("Authorization", "Bearer "+token)
			request.Header.Set("X-Admin-Release-Key", testKey)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tc.code || catalog.reads != tc.calls || catalog.writes != tc.calls {
				t.Fatalf("status=%d reads=%d updates=%d body=%s", response.Code, catalog.reads, catalog.writes, response.Body)
			}
		})
	}
}

func TestMangaEndpointsAndCatalogUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	temp := t.TempDir()
	catalogStore, err := catalog.Open(filepath.Join(temp, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer catalogStore.Close()
	listener := bufconn.Listen(1 << 20)
	grpcServer := catalog.NewGRPCServer(catalogStore)
	go grpcServer.Serve(listener)
	defer grpcServer.Stop()
	conn, err := grpc.NewClient("passthrough:///catalog-test", grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
		return listener.DialContext(ctx)
	}), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	userStore, err := db.Open(filepath.Join(temp, "users.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer userStore.Close()
	const testReleaseKey = "test-only-release-key"
	udp, err := udpnotify.Listen("127.0.0.1:0", testJWTSecret, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- udp.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	router := NewRouterWithRelease(userStore, testJWTSecret, catalogpb.NewCatalogClient(conn), library.NoopNotifier{}, testReleaseKey, udp.Publish)
	if response := performJSON(router, http.MethodGet, "/api/manga?q=Lanterns", nil, ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized search status = %d", response.Code)
	}
	registered := registerTestUser(t, router, "catalogreader")
	if registered.Code != http.StatusCreated {
		t.Fatalf("register status = %d, body = %s", registered.Code, registered.Body.String())
	}
	token := loginTestUser(t, router, "catalogreader", "correct-horse-9")
	receiver, err := net.Dial("udp", udp.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	control, _ := json.Marshal(map[string]any{"type": "subscribe", "token": token, "seq": 1, "all": true})
	if _, err := receiver.Write(control); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 2048)
	_ = receiver.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := receiver.Read(buffer)
	if err != nil || !bytes.Contains(buffer[:n], []byte(`"type":"subscribed"`)) {
		t.Fatalf("subscribe ACK = %q, %v", buffer[:n], err)
	}
	releaseRequest := func(id, key, token, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/admin/manga/"+id+"/release", bytes.NewBufferString(body))
		request.Header.Set("Content-Type", "application/json")
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		if key != "" {
			request.Header.Set("X-Admin-Release-Key", key)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}
	for _, tc := range []struct {
		name, id, key, token, body string
		status                     int
	}{
		{"missing JWT", "manga-001", testReleaseKey, "", `{"total_chapters":43}`, 401},
		{"invalid JWT", "manga-001", testReleaseKey, "invalid", `{"total_chapters":43}`, 401},
		{"missing key", "manga-001", "", token, `{"total_chapters":43}`, 403},
		{"wrong key", "manga-001", "wrong", token, `{"total_chapters":43}`, 403},
		{"invalid body", "manga-001", testReleaseKey, token, "[", 400},
		{"trailing JSON", "manga-001", testReleaseKey, token, `{"total_chapters":43} {}`, 400},
		{"nonpositive chapter", "manga-001", testReleaseKey, token, `{"total_chapters":0}`, 400},
		{"unknown manga", "missing", testReleaseKey, token, `{"total_chapters":43}`, 404},
	} {
		if got := releaseRequest(tc.id, tc.key, tc.token, tc.body); got.Code != tc.status {
			t.Errorf("%s: status=%d body=%s", tc.name, got.Code, got.Body)
		}
	}

	search := performJSON(router, http.MethodGet, "/api/manga?q=Lanterns&genre=Fantasy", nil, token)
	if search.Code != http.StatusOK {
		t.Fatalf("search status = %d, body = %s", search.Code, search.Body.String())
	}
	var searchBody struct {
		Items []mangaResponse `json:"items"`
		Total int32           `json:"total"`
	}
	if err := json.Unmarshal(search.Body.Bytes(), &searchBody); err != nil {
		t.Fatal(err)
	}
	if searchBody.Total != 1 || len(searchBody.Items) != 1 || searchBody.Items[0].ID != "manga-001" {
		t.Fatalf("search body = %#v", searchBody)
	}
	details := performJSON(router, http.MethodGet, "/api/manga/manga-001", nil, token)
	if details.Code != http.StatusOK {
		t.Fatalf("details status = %d, body = %s", details.Code, details.Body.String())
	}
	var detailBody mangaResponse
	if err := json.Unmarshal(details.Body.Bytes(), &detailBody); err != nil {
		t.Fatal(err)
	}
	if detailBody.Title != "Lanterns Beyond the Vale" {
		t.Fatalf("detail = %#v", detailBody)
	}
	if detailBody.TotalChapters != 42 {
		t.Fatalf("rejected release mutated manga: %#v", detailBody)
	}
	release := releaseRequest("manga-001", testReleaseKey, token, `{"total_chapters":43}`)
	if release.Code != http.StatusOK {
		t.Fatalf("release status = %d, body = %s", release.Code, release.Body.String())
	}
	var releaseBody struct {
		TotalChapters int32 `json:"total_chapters"`
	}
	if err := json.Unmarshal(release.Body.Bytes(), &releaseBody); err != nil {
		t.Fatal(err)
	}
	if releaseBody.TotalChapters != 43 {
		t.Fatalf("release response = %#v", releaseBody)
	}
	_ = receiver.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err = receiver.Read(buffer)
	var alert udpnotify.Alert
	if err != nil || json.Unmarshal(buffer[:n], &alert) != nil || alert.Type != "new_chapter" ||
		alert.MangaID != "manga-001" || alert.Title != detailBody.Title || alert.Chapter != 43 || alert.ReleasedAt.IsZero() {
		t.Fatalf("release alert = %q, %v", buffer[:n], err)
	}
	invalidRelease := releaseRequest("manga-001", testReleaseKey, token, `{"total_chapters":42}`)
	if invalidRelease.Code != http.StatusBadRequest {
		t.Fatalf("invalid release status = %d, body = %s", invalidRelease.Code, invalidRelease.Body.String())
	}
	if equal := releaseRequest("manga-001", testReleaseKey, token, `{"total_chapters":43}`); equal.Code != 400 {
		t.Fatalf("equal release: %d %s", equal.Code, equal.Body)
	}
	genres := performJSON(router, http.MethodGet, "/api/genres", nil, token)
	if genres.Code != http.StatusOK {
		t.Fatalf("genres status = %d, body = %s", genres.Code, genres.Body.String())
	}
	var genresBody struct {
		Genres []string `json:"genres"`
	}
	if err := json.Unmarshal(genres.Body.Bytes(), &genresBody); err != nil {
		t.Fatal(err)
	}
	if len(genresBody.Genres) != 4 {
		t.Fatalf("genres = %v", genresBody.Genres)
	}
	missing := performJSON(router, http.MethodGet, "/api/manga/missing", nil, token)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing manga status = %d, body = %s", missing.Code, missing.Body.String())
	}
	invalid := performJSON(router, http.MethodGet, "/api/manga?limit=51", nil, token)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid search status = %d, body = %s", invalid.Code, invalid.Body.String())
	}
	emptyQuery := performJSON(router, http.MethodGet, "/api/manga", nil, token)
	if emptyQuery.Code != http.StatusBadRequest {
		t.Fatalf("empty query status = %d, body = %s", emptyQuery.Code, emptyQuery.Body.String())
	}

	grpcServer.Stop()
	if got := releaseRequest("manga-001", testReleaseKey, token, `{"total_chapters":44}`); got.Code != 503 {
		t.Fatalf("release with Catalog stopped: %d %s", got.Code, got.Body)
	}
	_ = receiver.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if n, err := receiver.Read(buffer); err == nil {
		t.Fatalf("additional alert from rejected release: %q", buffer[:n])
	}
	health := performJSON(router, http.MethodGet, "/api/health", nil, "")
	if health.Code != http.StatusOK {
		t.Fatalf("health after catalog stop status = %d", health.Code)
	}
	down := performJSON(router, http.MethodGet, "/api/manga?q=Lanterns", nil, token)
	if down.Code != http.StatusServiceUnavailable {
		t.Fatalf("search with catalog stopped status = %d, body = %s", down.Code, down.Body.String())
	}
	var downBody struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(down.Body.Bytes(), &downBody); err != nil {
		t.Fatal(err)
	}
	if downBody.Error.Code != "service_unavailable" {
		t.Fatalf("search with catalog stopped error code = %q", downBody.Error.Code)
	}
}
