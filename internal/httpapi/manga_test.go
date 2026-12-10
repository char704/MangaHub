package httpapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/ThanhThien334/MangaHub/internal/catalog"
	"github.com/ThanhThien334/MangaHub/internal/db"
	"github.com/ThanhThien334/MangaHub/proto/catalogpb"
	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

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
	router := NewRouterWithCatalog(userStore, testJWTSecret, catalogpb.NewCatalogClient(conn))
	if response := performJSON(router, http.MethodGet, "/api/manga?q=Lanterns", nil, ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized search status = %d", response.Code)
	}
	registered := registerTestUser(t, router, "catalogreader")
	if registered.Code != http.StatusCreated {
		t.Fatalf("register status = %d, body = %s", registered.Code, registered.Body.String())
	}
	token := loginTestUser(t, router, "catalogreader", "correct-horse-9")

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
	release := performJSON(router, http.MethodPost, "/api/admin/manga/manga-001/release", map[string]int32{"total_chapters": 43}, token)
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
	invalidRelease := performJSON(router, http.MethodPost, "/api/admin/manga/manga-001/release", map[string]int32{"total_chapters": 42}, token)
	if invalidRelease.Code != http.StatusBadRequest {
		t.Fatalf("invalid release status = %d, body = %s", invalidRelease.Code, invalidRelease.Body.String())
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
