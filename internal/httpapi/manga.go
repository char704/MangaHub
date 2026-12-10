package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/ThanhThien334/MangaHub/internal/udpnotify"
	"github.com/ThanhThien334/MangaHub/proto/catalogpb"
	"github.com/gin-gonic/gin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type mangaHandler struct {
	catalog  catalogpb.CatalogClient
	adminKey string
	publish  func(udpnotify.Alert)
}

type mangaResponse struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Author        string   `json:"author"`
	Description   string   `json:"description"`
	Status        string   `json:"status"`
	TotalChapters int32    `json:"total_chapters"`
	CoverURL      string   `json:"cover_url"`
	Genres        []string `json:"genres"`
}

func (h *mangaHandler) search(c *gin.Context) {
	limit := int64(20)
	if value := c.Query("limit"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 32)
		if err != nil {
			writeError(c, http.StatusBadRequest, "invalid_request", "limit must be an integer")
			return
		}
		limit = parsed
	}
	offset := int64(0)
	if value := c.Query("offset"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 32)
		if err != nil {
			writeError(c, http.StatusBadRequest, "invalid_request", "offset must be an integer")
			return
		}
		offset = parsed
	}
	if limit < 1 || limit > 50 || offset < 0 {
		writeError(c, http.StatusBadRequest, "invalid_request", "limit must be between 1 and 50 and offset must be non-negative")
		return
	}
	client := h.catalogClient(c)
	if client == nil {
		return
	}
	ctx, cancel := catalogContext(c)
	defer cancel()
	query := c.Query("q")
	if query == "" {
		query = c.Query("query")
	}
	response, err := client.SearchManga(ctx, &catalogpb.SearchMangaRequest{
		Query: query, Genre: c.Query("genre"), Limit: int32(limit), Offset: int32(offset),
	})
	if err != nil {
		writeGRPCError(c, err)
		return
	}
	items := make([]mangaResponse, 0, len(response.GetMangas()))
	for _, manga := range response.GetMangas() {
		items = append(items, fromProto(manga))
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": response.GetTotal(), "limit": limit, "offset": offset})
}

func (h *mangaHandler) get(c *gin.Context) {
	client := h.catalogClient(c)
	if client == nil {
		return
	}
	ctx, cancel := catalogContext(c)
	defer cancel()
	manga, err := client.GetManga(ctx, &catalogpb.GetMangaRequest{Id: c.Param("id")})
	if err != nil {
		writeGRPCError(c, err)
		return
	}
	c.JSON(http.StatusOK, fromProto(manga))
}

func (h *mangaHandler) genres(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"genres": []string{"Action", "Fantasy", "Romance", "Slice of Life"}})
}

func (h *mangaHandler) release(c *gin.Context) {
	key := c.GetHeader("X-Admin-Release-Key")
	provided, expected := sha256.Sum256([]byte(key)), sha256.Sum256([]byte(h.adminKey))
	if h.adminKey == "" || key == "" || subtle.ConstantTimeCompare(provided[:], expected[:]) != 1 {
		writeError(c, http.StatusForbidden, "forbidden", "release authorization required")
		return
	}
	client := h.catalogClient(c)
	if client == nil {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var request struct {
		TotalChapters int32 `json:"total_chapters"`
	}
	decoder := json.NewDecoder(c.Request.Body)
	if err := decoder.Decode(&request); err != nil || request.TotalChapters < 1 || decoder.Decode(new(any)) != io.EOF {
		writeError(c, http.StatusBadRequest, "invalid_request", "total_chapters must be a positive integer")
		return
	}
	ctx, cancel := catalogContext(c)
	defer cancel()
	manga, err := client.GetManga(ctx, &catalogpb.GetMangaRequest{Id: c.Param("id")})
	if err != nil {
		writeGRPCError(c, err)
		return
	}
	response, err := client.UpdateChapters(ctx, &catalogpb.UpdateChaptersRequest{
		MangaId: c.Param("id"), TotalChapters: request.TotalChapters,
	})
	if err != nil {
		writeGRPCError(c, err)
		return
	}
	if h.publish != nil {
		h.publish(udpnotify.Alert{
			Type: "new_chapter", MangaID: response.GetMangaId(), Title: manga.GetTitle(),
			Chapter: response.GetTotalChapters(), ReleasedAt: time.Now().UTC(),
		})
	}
	c.JSON(http.StatusOK, gin.H{"manga_id": response.GetMangaId(), "total_chapters": response.GetTotalChapters()})
}

func (h *mangaHandler) catalogClient(c *gin.Context) catalogpb.CatalogClient {
	if h.catalog == nil {
		writeError(c, http.StatusServiceUnavailable, "service_unavailable", "catalog service is unavailable")
		return nil
	}
	return h.catalog
}

func catalogContext(c *gin.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
	return ctx, cancel
}

func writeGRPCError(c *gin.Context, err error) {
	switch status.Code(err) {
	case codes.NotFound:
		writeError(c, http.StatusNotFound, "not_found", "manga not found")
	case codes.InvalidArgument:
		writeError(c, http.StatusBadRequest, "invalid_request", status.Convert(err).Message())
	case codes.Unavailable, codes.DeadlineExceeded:
		writeError(c, http.StatusServiceUnavailable, "service_unavailable", "catalog service is unavailable")
	default:
		writeError(c, http.StatusInternalServerError, "internal", "could not process catalog request")
	}
}

func fromProto(manga *catalogpb.Manga) mangaResponse {
	return mangaResponse{
		ID: manga.GetId(), Title: manga.GetTitle(), Author: manga.GetAuthor(),
		Description: manga.GetDescription(), Status: manga.GetStatus(),
		TotalChapters: manga.GetTotalChapters(), CoverURL: manga.GetCoverUrl(), Genres: manga.GetGenres(),
	}
}
