package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLibraryClientContractsAndConflict(t *testing.T) {
	const full = `{"manga_id":"manga-001","entry_id":"e1","title":"Lanterns","total_chapters":42,"status":"reading","chapter":0,"version":1}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer jwt" || r.Header.Get("X-Session-ID") != "tcp-session" {
			t.Error("request missing authentication or session correlation")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/library":
			fmt.Fprint(w, `{"items":[`+full+`]}`)
		case "POST /api/library":
			w.WriteHeader(201)
			fmt.Fprint(w, full)
		case "PATCH /api/library/manga-001":
			if r.URL.Query().Get("expected_entry_id") != "e1" {
				t.Error("status request missing lifetime identity")
			}
			fmt.Fprint(w, `{"manga_id":"manga-001","entry_id":"e1","status":"completed","chapter":0,"version":1}`)
		case "PUT /api/library/manga-001/progress":
			var body struct {
				Chapter  int64  `json:"chapter"`
				Version  int64  `json:"expected_version"`
				Identity string `json:"expected_entry_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Chapter != 3 || body.Version != 1 || body.Identity != "e1" {
				t.Errorf("unexpected progress request: %+v, %v", body, err)
			}
			w.WriteHeader(409)
			fmt.Fprint(w, `{"error":{"code":"conflict","message":"stale"},"current":{"manga_id":"manga-001","entry_id":"e2","chapter":0,"version":1}}`)
		case "DELETE /api/library/manga-001":
			if r.URL.Query().Get("expected_entry_id") != "e1" {
				t.Error("delete request missing lifetime identity")
			}
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	api := NewAPIClient(server.URL)
	api.SetToken("jwt")
	api.SetSyncSession("jwt", "tcp-session")
	api.SetSyncSession("superseded-jwt", "wrong-session")
	ctx := context.Background()
	items, err := api.ListLibrary(ctx)
	if err != nil || len(items) != 1 || items[0].TotalChapters != 42 {
		t.Fatalf("library = %+v, %v", items, err)
	}
	item, err := api.AddToLibrary(ctx, "manga-001", "reading")
	if err != nil || item != items[0] {
		t.Fatalf("created = %+v, %v", item, err)
	}
	entry, err := api.UpdateStatus(ctx, item.ReadingProgress, "completed")
	if err != nil || entry.Status != "completed" || entry.EntryID != "e1" {
		t.Fatalf("updated = %+v, %v", entry, err)
	}
	_, err = api.UpdateProgress(ctx, item.ReadingProgress, 3)
	var conflict *APIError
	if !errors.As(err, &conflict) || conflict.StatusCode != 409 || conflict.Current == nil || conflict.Current.EntryID != "e2" {
		t.Fatalf("conflict = %+v", err)
	}
	if err := api.RemoveFromLibrary(ctx, item.ReadingProgress); err != nil {
		t.Fatal(err)
	}
}
