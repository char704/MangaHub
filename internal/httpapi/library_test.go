package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ThanhThien334/MangaHub/internal/auth"
	"github.com/ThanhThien334/MangaHub/internal/db"
	"github.com/ThanhThien334/MangaHub/internal/library"
	"github.com/ThanhThien334/MangaHub/proto/catalogpb"
	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	libraryPath      = "/api/library"
	testEntryPath    = libraryPath + "/manga-001"
	testProgressPath = testEntryPath + "/progress"
)

type libraryCatalog struct {
	catalogpb.CatalogClient
	unavailable atomic.Bool
}

func (c *libraryCatalog) GetManga(_ context.Context, request *catalogpb.GetMangaRequest, _ ...grpc.CallOption) (*catalogpb.Manga, error) {
	if c.unavailable.Load() {
		return nil, status.Error(codes.Unavailable, "catalog is offline")
	}
	id := request.GetId()
	if id != "manga-001" && id != "manga-002" {
		return nil, status.Error(codes.NotFound, "manga not found")
	}
	return &catalogpb.Manga{Id: id, Title: "Title for " + id, TotalChapters: 42}, nil
}

func TestLibraryAuthenticationAndIsolation(t *testing.T) {
	router, alice, bob, bobID, _ := libraryTestRouter(t)
	for _, request := range []struct{ method, path string }{
		{"GET", libraryPath}, {"POST", libraryPath}, {"PATCH", testEntryPath},
		{"PUT", testProgressPath}, {"DELETE", testEntryPath},
	} {
		for _, token := range []string{"", "invalid-token"} {
			checkLibraryResponse(t, libraryRequest(router, request.method, request.path, `{}`, token), 401, "unauthorized")
		}
	}
	created := libraryRequest(router, "POST", libraryPath,
		fmt.Sprintf(`{"manga_id":"manga-001","status":"reading","user_id":%q}`, bobID), alice)
	checkLibraryResponse(t, created, 201, "")
	item := decodeLibraryResponse[library.Item](t, created)
	if item.Title != "Title for manga-001" || item.TotalChapters != 42 || item.Chapter != 0 || item.Version != 1 {
		t.Fatalf("created item = %+v", item)
	}
	for _, token := range []string{alice, bob} {
		list := listLibrary(t, router, token)
		if (token == alice && (len(list) != 1 || list[0] != item)) || (token == bob && (list == nil || len(list) != 0)) {
			t.Fatalf("user library = %+v", list)
		}
	}
	for _, req := range []struct{ method, suffix, body string }{
		{"PATCH", "", `{"status":"completed"}`},
		{"PUT", "/progress", `{"chapter":12}`},
		{"DELETE", "", ""},
	} {
		ownedByAlice := libraryRequest(router, req.method, testEntryPath+req.suffix, req.body, bob)
		missing := libraryRequest(router, req.method, libraryPath+"/does-not-exist"+req.suffix, req.body, bob)
		checkLibraryResponse(t, ownedByAlice, 404, "not_found")
		if ownedByAlice.Body.String() != missing.Body.String() || missing.Code != ownedByAlice.Code {
			t.Fatalf("%s reveals another user's membership", req.method)
		}
	}
	if list := listLibrary(t, router, alice); len(list) != 1 || list[0] != item {
		t.Fatalf("Alice's library changed: %+v", list)
	}
	checkLibraryResponse(t, libraryRequest(router, "POST", libraryPath, `{"manga_id":"manga-001","status":"dropped"}`, bob), 201, "")
	checkLibraryResponse(t, libraryRequest(router, "PUT", testProgressPath, `{"chapter":12,"user_id":"forged"}`, bob), 200, "")
	if a, b := listLibrary(t, router, alice), listLibrary(t, router, bob); a[0] != item || b[0].Chapter != 12 || b[0].Status != "dropped" {
		t.Fatalf("unexpected cross-user state: Alice %+v, Bob %+v", a, b)
	}
}

func TestLibraryLifecycleAndProgressValidation(t *testing.T) {
	router, alice, _, _, _ := libraryTestRouter(t)
	for _, tc := range []struct {
		body string
		code int
		err  string
	}{
		{`{"manga_id":"missing","status":"reading"}`, 404, "not_found"},
		{`{"manga_id":"manga-001","status":"invalid"}`, 400, "invalid_request"},
		{`{"manga_id":" ","status":"reading"}`, 400, "invalid_request"},
		{`{"manga_id":"manga-001","status":"reading"} {}`, 400, "invalid_request"},
		{`{"manga_id":"manga-001","status":"plan_to_read"}`, 201, ""},
		{`{"manga_id":"manga-001","status":"reading"}`, 409, "conflict"},
		{`{"manga_id":"manga-002","status":"dropped"}`, 201, ""},
	} {
		checkLibraryResponse(t, libraryRequest(router, "POST", libraryPath, tc.body, alice), tc.code, tc.err)
	}
	list := listLibrary(t, router, alice)
	if len(list) != 2 || list[0].AddedAt < list[1].AddedAt || (list[0].AddedAt == list[1].AddedAt && list[0].MangaID > list[1].MangaID) {
		t.Fatalf("library did not return two items in deterministic order: %+v", list)
	}

	request := func(body string) *httptest.ResponseRecorder {
		return libraryRequest(router, "PUT", testProgressPath, body, alice)
	}
	zero := request(`{"chapter":0,"expected_version":1}`)
	checkLibraryResponse(t, zero, 200, "")
	if got := decodeLibraryResponse[db.ReadingProgress](t, zero); got.Chapter != 0 || got.Version != 2 {
		t.Fatalf("zero progress = %+v", got)
	}
	maximum := request(`{"chapter":42}`)
	checkLibraryResponse(t, maximum, 200, "")
	current := decodeLibraryResponse[db.ReadingProgress](t, maximum)
	if current.Chapter != 42 || current.Version != 3 {
		t.Fatalf("maximum progress = %+v", current)
	}
	for _, body := range []string{
		`{}`, `{"chapter":null}`, `{"chapter":-1}`, `{"chapter":43}`, `{"chapter":1.5}`, `{"chapter":"12"}`,
		`{"chapter":1,"expected_version":0}`, `{"chapter":1,"expected_version":-1}`,
		`{"chapter":1,"expected_version":null}`, `{"chapter":1,"expected_version":1.5}`,
		`{"chapter":1,"expected_version":"3"}`, `{"chapter":1,"expected_version":9223372036854775808}`,
	} {
		t.Run(body, func(t *testing.T) { checkLibraryResponse(t, request(body), 400, "invalid_request") })
	}
	conflict := request(`{"chapter":1,"expected_version":2}`)
	checkLibraryResponse(t, conflict, 409, "conflict")
	if result := decodeLibraryResponse[struct {
		Current db.ReadingProgress `json:"current"`
	}](t, conflict); result.Current != current {
		t.Fatalf("conflict returned %+v, want %+v", result.Current, current)
	}
	checkLibraryResponse(t, libraryRequest(router, "PATCH", testEntryPath, `{"status":"invalid"}`, alice), 400, "invalid_request")
	changed := libraryRequest(router, "PATCH", testEntryPath, `{"status":"completed"}`, alice)
	checkLibraryResponse(t, changed, 200, "")
	if entry := decodeLibraryResponse[db.LibraryEntry](t, changed); entry.Status != "completed" || entry.ReadingProgress != current {
		t.Fatalf("status update changed progress: %+v", entry)
	}
	checkLibraryResponse(t, libraryRequest(router, "DELETE", testEntryPath, "", alice), 204, "")
	checkLibraryResponse(t, libraryRequest(router, "DELETE", testEntryPath, "", alice), 404, "not_found")
	checkLibraryResponse(t, request(`{"chapter":1}`), 404, "not_found")
}

func TestLibraryCatalogOutage(t *testing.T) {
	router, alice, bob, _, catalog := libraryTestRouter(t)
	checkLibraryResponse(t, libraryRequest(router, "POST", libraryPath, `{"manga_id":"manga-001","status":"reading"}`, alice), 201, "")
	catalog.unavailable.Store(true)
	checkLibraryResponse(t, libraryRequest(router, "GET", libraryPath, "", alice), 503, "service_unavailable")
	checkLibraryResponse(t, libraryRequest(router, "POST", libraryPath, `{"manga_id":"manga-002","status":"reading"}`, alice), 503, "service_unavailable")
	checkLibraryResponse(t, libraryRequest(router, "PUT", testProgressPath, `{"chapter":12}`, alice), 503, "service_unavailable")
	checkLibraryResponse(t, libraryRequest(router, "PUT", testProgressPath, `{"chapter":12}`, bob), 404, "not_found")
	checkLibraryResponse(t, libraryRequest(router, "GET", "/api/health", "", ""), 200, "")
	checkLibraryResponse(t, libraryRequest(router, "PATCH", testEntryPath, `{"status":"completed"}`, alice), 200, "")
	checkLibraryResponse(t, libraryRequest(router, "DELETE", testEntryPath, "", alice), 204, "")
	if items := listLibrary(t, router, alice); items == nil || len(items) != 0 {
		t.Fatalf("empty library while Catalog is offline = %+v", items)
	}
	catalog.unavailable.Store(false)
	checkLibraryResponse(t, libraryRequest(router, "POST", libraryPath, `{"manga_id":"manga-001","status":"reading"}`, alice), 201, "")
	checkLibraryResponse(t, libraryRequest(router, "PUT", testProgressPath, `{"chapter":42,"expected_version":1}`, alice), 200, "")
}

func TestLibraryProgressRejectsOldEntryIdentity(t *testing.T) {
	router, alice, _, _, _ := libraryTestRouter(t)
	create := func() library.Item {
		response := libraryRequest(router, "POST", libraryPath, `{"manga_id":"manga-001","status":"reading"}`, alice)
		checkLibraryResponse(t, response, 201, "")
		return decodeLibraryResponse[library.Item](t, response)
	}
	original := create()
	checkLibraryResponse(t, libraryRequest(router, "DELETE", testEntryPath, "", alice), 204, "")
	replacement := create()
	if original.EntryID == "" || replacement.EntryID == "" || original.EntryID == replacement.EntryID || replacement.Version != 1 {
		t.Fatalf("entry identities = %q, %q; replacement version %d", original.EntryID, replacement.EntryID, replacement.Version)
	}
	oldTarget := testEntryPath + "?expected_entry_id=" + original.EntryID
	checkLibraryResponse(t, libraryRequest(router, "PATCH", oldTarget, `{"status":"dropped"}`, alice), 409, "conflict")
	checkLibraryResponse(t, libraryRequest(router, "DELETE", oldTarget, "", alice), 409, "conflict")
	update := func(id string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"chapter":12,"expected_version":1,"expected_entry_id":%q}`, id)
		return libraryRequest(router, "PUT", testProgressPath, body, alice)
	}
	conflict := update(original.EntryID)
	checkLibraryResponse(t, conflict, 409, "conflict")
	if result := decodeLibraryResponse[struct {
		Current db.ReadingProgress `json:"current"`
	}](t, conflict); result.Current != replacement.ReadingProgress {
		t.Fatalf("stale lifetime returned %+v, want %+v", result.Current, replacement.ReadingProgress)
	}
	applied := update(replacement.EntryID)
	checkLibraryResponse(t, applied, 200, "")
	if result := decodeLibraryResponse[db.ReadingProgress](t, applied); result.EntryID != replacement.EntryID || result.Chapter != 12 || result.Version != 2 {
		t.Fatalf("replacement progress = %+v", result)
	}
}

func TestLibraryConcurrentWrites(t *testing.T) {
	router, alice, _, _, _ := libraryTestRouter(t)
	const requests = 8
	concurrent := func(send func(int) *httptest.ResponseRecorder) []*httptest.ResponseRecorder {
		results := make([]*httptest.ResponseRecorder, requests)
		var workers sync.WaitGroup
		start := make(chan struct{})
		for i := range requests {
			workers.Go(func() {
				<-start
				results[i] = send(i)
			})
		}
		close(start)
		workers.Wait()
		return results
	}
	adds := concurrent(func(_ int) *httptest.ResponseRecorder {
		return libraryRequest(router, "POST", libraryPath, `{"manga_id":"manga-001","status":"reading"}`, alice)
	})
	checkOneLibraryWinner(t, adds, 201)
	updates := concurrent(func(i int) *httptest.ResponseRecorder {
		return libraryRequest(router, "PUT", testProgressPath, fmt.Sprintf(`{"chapter":%d,"expected_version":1}`, i+1), alice)
	})
	winner := decodeLibraryResponse[db.ReadingProgress](t, checkOneLibraryWinner(t, updates, 200))
	for _, result := range updates {
		if result.Code == 409 {
			conflict := decodeLibraryResponse[struct {
				Current db.ReadingProgress `json:"current"`
			}](t, result)
			if conflict.Current != winner {
				t.Fatalf("conflict = %+v, want winner %+v", conflict.Current, winner)
			}
		}
	}
	if items := listLibrary(t, router, alice); winner.Version != 2 || len(items) != 1 || items[0].ReadingProgress != winner {
		t.Fatalf("conditional writes left unexpected progress: %+v", items)
	}

	results := concurrent(func(i int) *httptest.ResponseRecorder {
		return libraryRequest(router, "PUT", testProgressPath, fmt.Sprintf(`{"chapter":%d}`, i+20), alice)
	})
	versions := make(map[int64]bool)
	var last db.ReadingProgress
	for _, result := range results {
		checkLibraryResponse(t, result, 200, "")
		progress := decodeLibraryResponse[db.ReadingProgress](t, result)
		if versions[progress.Version] || progress.Version <= 2 || progress.Version > 2+requests {
			t.Fatalf("unexpected last-write-wins version: %+v", progress)
		}
		versions[progress.Version] = true
		if progress.Version > last.Version {
			last = progress
		}
	}
	if items := listLibrary(t, router, alice); len(items) != 1 || items[0].ReadingProgress != last {
		t.Fatalf("last committed progress = %+v, want %+v", items, last)
	}
}

func checkOneLibraryWinner(t *testing.T, results []*httptest.ResponseRecorder, success int) *httptest.ResponseRecorder {
	t.Helper()
	var winner *httptest.ResponseRecorder
	for _, result := range results {
		if result.Code == success {
			if winner != nil {
				t.Fatal("more than one concurrent write succeeded")
			}
			winner = result
		} else {
			checkLibraryResponse(t, result, 409, "conflict")
		}
	}
	if winner == nil {
		t.Fatal("no concurrent write succeeded")
	}
	return winner
}

func libraryTestRouter(t *testing.T) (*gin.Engine, string, string, string, *libraryCatalog) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store, err := db.Open(filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	token := func(name string) (string, string) {
		user, err := store.CreateUser(context.Background(), name, "", "test-hash")
		if err != nil {
			t.Fatal(err)
		}
		token, err := auth.NewToken(user.ID, user.Username, testJWTSecret)
		if err != nil {
			t.Fatal(err)
		}
		return token, user.ID
	}
	alice, _ := token("alice")
	bob, bobID := token("bob")
	catalog := &libraryCatalog{}
	return NewRouterWithCatalog(store, testJWTSecret, catalog), alice, bob, bobID, catalog
}

func libraryRequest(router http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func checkLibraryResponse(t *testing.T, response *httptest.ResponseRecorder, code int, errorCode string) {
	t.Helper()
	if response.Code != code {
		t.Fatalf("status = %d, want %d, body = %s", response.Code, code, response.Body)
	}
	if errorCode != "" {
		envelope := decodeLibraryResponse[struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}](t, response)
		if envelope.Error.Code != errorCode || envelope.Error.Message == "" {
			t.Fatalf("error envelope = %+v, want %q and a message", envelope, errorCode)
		}
	}
}

func listLibrary(t *testing.T, router http.Handler, token string) []library.Item {
	t.Helper()
	response := libraryRequest(router, "GET", libraryPath, "", token)
	checkLibraryResponse(t, response, 200, "")
	return decodeLibraryResponse[struct {
		Items []library.Item `json:"items"`
	}](t, response).Items
}

func decodeLibraryResponse[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var body T
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %s: %v", response.Body, err)
	}
	return body
}
