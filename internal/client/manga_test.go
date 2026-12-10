package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCatalogRequests(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected method or authorization for %s", r.URL)
		}
		switch r.URL.EscapedPath() {
		case "/api/manga":
			q := r.URL.Query()
			if q.Get("q") != "Lanterns & café + %" || q.Get("genre") != "Slice of Life" || q.Get("limit") != "20" || q.Get("offset") != "20" {
				t.Errorf("unexpected query: %v", q)
			}
			fmt.Fprint(w, `{"items":[],"total":20,"limit":20,"offset":20}`)
		case "/api/manga/id%3F%23":
			fmt.Fprint(w, `{"id":"id?#","title":"Lanterns Beyond the Vale","author":"Minh An","genres":["Fantasy"],"status":"ongoing","total_chapters":42,"description":"A courier follows living lanterns.","cover_url":"/cover.jpg"}`)
		case "/api/genres":
			fmt.Fprint(w, `{"genres":["Action","Fantasy","Romance","Slice of Life"]}`)
		default:
			t.Errorf("unexpected path %q", r.URL.EscapedPath())
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	api := NewAPIClient(server.URL)
	api.SetToken("test-token")

	page, err := api.SearchManga(ctx, MangaSearch{Query: "Lanterns & café + %", Genre: "Slice of Life", Limit: 20, Offset: 20})
	if err != nil || len(page.Items) != 0 || page.Total != 20 || page.Limit != 20 || page.Offset != 20 {
		t.Fatalf("page = %+v, err = %v", page, err)
	}
	manga, err := api.GetManga(ctx, "id?#")
	if err != nil || manga.ID != "id?#" || manga.Title != "Lanterns Beyond the Vale" ||
		manga.Author != "Minh An" || len(manga.Genres) != 1 || manga.Genres[0] != "Fantasy" ||
		manga.Status != "ongoing" || manga.TotalChapters != 42 || manga.Description == "" || manga.CoverURL != "/cover.jpg" {
		t.Fatalf("manga = %+v, err = %v", manga, err)
	}
	genres, err := api.ListGenres(ctx)
	if err != nil || len(genres) != 4 || genres[3] != "Slice of Life" {
		t.Fatalf("genres = %v, err = %v", genres, err)
	}
}

func TestCatalogAPIErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
	}{
		{http.StatusBadRequest, "invalid_request"},
		{http.StatusUnauthorized, "unauthorized"},
		{http.StatusNotFound, "not_found"},
		{http.StatusServiceUnavailable, "service_unavailable"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"error":{"code":%q,"message":"API error message"}}`, tc.code)
			}))
			defer server.Close()
			_, err := NewAPIClient(server.URL).GetManga(context.Background(), "manga-001")
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != tc.status || apiErr.Code != tc.code || apiErr.Error() != "API error message" {
				t.Fatalf("API error = %v", err)
			}
		})
	}
}

func TestCatalogRequestCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("canceled catalog request reached server")
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewAPIClient(server.URL).ListGenres(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
}
