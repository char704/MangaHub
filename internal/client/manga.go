package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

type Manga struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Author        string   `json:"author"`
	Genres        []string `json:"genres"`
	Status        string   `json:"status"`
	TotalChapters int      `json:"total_chapters"`
	Description   string   `json:"description"`
	CoverURL      string   `json:"cover_url"`
}

type MangaSearch struct {
	Query  string
	Genre  string
	Limit  int
	Offset int
}

type MangaPage struct {
	Items  []Manga `json:"items"`
	Total  int     `json:"total"`
	Limit  int     `json:"limit"`
	Offset int     `json:"offset"`
}

func (c *APIClient) SearchManga(ctx context.Context, search MangaSearch) (MangaPage, error) {
	query := url.Values{
		"q":      {search.Query},
		"limit":  {strconv.Itoa(search.Limit)},
		"offset": {strconv.Itoa(search.Offset)},
	}
	if search.Genre != "" {
		query.Set("genre", search.Genre)
	}
	var page MangaPage
	err := c.getJSON(ctx, "/api/manga?"+query.Encode(), &page)
	return page, err
}

func (c *APIClient) GetManga(ctx context.Context, id string) (Manga, error) {
	var manga Manga
	err := c.getJSON(ctx, "/api/manga/"+url.PathEscape(id), &manga)
	return manga, err
}

func (c *APIClient) ListGenres(ctx context.Context) ([]string, error) {
	var result struct {
		Genres []string `json:"genres"`
	}
	err := c.getJSON(ctx, "/api/genres", &result)
	return result.Genres, err
}

func (c *APIClient) getJSON(ctx context.Context, path string, result any) error {
	return c.requestJSON(ctx, http.MethodGet, path, nil, http.StatusOK, result)
}

func (c *APIClient) requestJSON(ctx context.Context, method, path string, payload any, status int, result any) error {
	resp, err := c.request(ctx, method, path, payload)
	if err != nil {
		return err
	}
	if resp.StatusCode != status {
		return decodeAPIError(resp)
	}
	defer resp.Body.Close()
	if result == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result); err != nil {
		return fmt.Errorf("decode API response: %w", err)
	}
	return nil
}
