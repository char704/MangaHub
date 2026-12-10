package client

import (
	"context"
	"net/http"
	"net/url"
)

const libraryPath = "/api/library"

type ReadingProgress struct {
	MangaID   string `json:"manga_id"`
	EntryID   string `json:"entry_id"`
	Chapter   int64  `json:"chapter"`
	Version   int64  `json:"version"`
	UpdatedAt string `json:"updated_at"`
}

type PersonalEntry struct {
	ReadingProgress
	Status  string `json:"status"`
	AddedAt string `json:"added_at"`
}

type LibraryItem struct {
	PersonalEntry
	Title         string `json:"title"`
	TotalChapters int64  `json:"total_chapters"`
}

func (c *APIClient) ListLibrary(ctx context.Context) ([]LibraryItem, error) {
	var response struct {
		Items []LibraryItem `json:"items"`
	}
	err := c.getJSON(ctx, libraryPath, &response)
	return response.Items, err
}

func (c *APIClient) AddToLibrary(ctx context.Context, mangaID, status string) (LibraryItem, error) {
	var item LibraryItem
	payload := map[string]string{"manga_id": mangaID, "status": status}
	err := c.requestJSON(ctx, http.MethodPost, libraryPath, payload, http.StatusCreated, &item)
	return item, err
}

func (c *APIClient) UpdateStatus(ctx context.Context, progress ReadingProgress, status string) (PersonalEntry, error) {
	var entry PersonalEntry
	err := c.requestJSON(ctx, http.MethodPatch, libraryEntryPath(progress),
		map[string]string{"status": status}, http.StatusOK, &entry)
	return entry, err
}

func (c *APIClient) RemoveFromLibrary(ctx context.Context, progress ReadingProgress) error {
	return c.requestJSON(ctx, http.MethodDelete, libraryEntryPath(progress), nil, http.StatusNoContent, nil)
}

func libraryEntryPath(progress ReadingProgress) string {
	return libraryPath + "/" + url.PathEscape(progress.MangaID) + "?" + url.Values{"expected_entry_id": {progress.EntryID}}.Encode()
}

func (c *APIClient) UpdateProgress(ctx context.Context, progress ReadingProgress, chapter int64) (ReadingProgress, error) {
	var saved ReadingProgress
	payload := struct {
		Chapter         int64  `json:"chapter"`
		ExpectedVersion int64  `json:"expected_version"`
		ExpectedEntryID string `json:"expected_entry_id"`
	}{chapter, progress.Version, progress.EntryID}
	err := c.requestJSON(ctx, http.MethodPut, libraryPath+"/"+url.PathEscape(progress.MangaID)+"/progress",
		payload, http.StatusOK, &saved)
	return saved, err
}
