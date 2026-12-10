package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/ThanhThien334/MangaHub/internal/auth"
	"github.com/ThanhThien334/MangaHub/internal/db"
	"github.com/ThanhThien334/MangaHub/internal/library"
	"github.com/gin-gonic/gin"
)

type libraryHandler struct{ service *library.Service }

func registerLibraryRoutes(router *gin.Engine, jwtSecret string, service *library.Service) {
	handler := libraryHandler{service: service}
	group := router.Group("/api/library", auth.RequireAuth(jwtSecret), func(c *gin.Context) {
		if sessionID := c.GetHeader("X-Session-ID"); len(sessionID) == 36 {
			c.Request = c.Request.WithContext(library.WithSessionID(c.Request.Context(), sessionID))
		}
		c.Next()
	})
	group.GET("", handler.list)
	group.POST("", handler.add)
	group.PATCH("/:manga_id", handler.setStatus)
	group.DELETE("/:manga_id", handler.delete)
	group.PUT("/:manga_id/progress", handler.updateProgress)
}

func (h libraryHandler) list(c *gin.Context) {
	userID, _ := auth.UserID(c)
	items, err := h.service.List(c.Request.Context(), userID)
	if err != nil {
		writeLibraryError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h libraryHandler) add(c *gin.Context) {
	var input struct {
		MangaID string `json:"manga_id"`
		Status  string `json:"status"`
	}
	if !bindLibraryJSON(c, &input) {
		return
	}
	userID, _ := auth.UserID(c)
	item, err := h.service.Add(c.Request.Context(), userID, input.MangaID, input.Status)
	if err != nil {
		writeLibraryError(c, err)
		return
	}
	c.JSON(http.StatusCreated, item)
}

func (h libraryHandler) setStatus(c *gin.Context) {
	var input struct {
		Status string `json:"status"`
	}
	if !bindLibraryJSON(c, &input) {
		return
	}
	userID, _ := auth.UserID(c)
	expected, ok := libraryEntryQuery(c)
	if !ok {
		return
	}
	entry, err := h.service.SetStatus(c.Request.Context(), userID, c.Param("manga_id"), input.Status, expected)
	if err != nil {
		writeLibraryError(c, err)
		return
	}
	c.JSON(http.StatusOK, entry)
}

func (h libraryHandler) delete(c *gin.Context) {
	userID, _ := auth.UserID(c)
	expected, ok := libraryEntryQuery(c)
	if !ok {
		return
	}
	if err := h.service.Delete(c.Request.Context(), userID, c.Param("manga_id"), expected); err != nil {
		writeLibraryError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func libraryEntryQuery(c *gin.Context) (*string, bool) {
	values, supplied := c.GetQueryArray("expected_entry_id")
	if !supplied {
		return nil, true
	}
	if len(values) != 1 || strings.TrimSpace(values[0]) == "" || len(values[0]) > 64 {
		writeError(c, http.StatusBadRequest, "invalid_request", "expected_entry_id must be a nonempty entry identity")
		return nil, false
	}
	return &values[0], true
}

func (h libraryHandler) updateProgress(c *gin.Context) {
	var input struct {
		Chapter         *int64          `json:"chapter"`
		ExpectedVersion json.RawMessage `json:"expected_version"`
		ExpectedEntryID json.RawMessage `json:"expected_entry_id"`
	}
	if !bindLibraryJSON(c, &input) {
		return
	}
	if input.Chapter == nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "chapter is required")
		return
	}
	var expected *int64
	if input.ExpectedVersion != nil {
		version, err := strconv.ParseInt(string(input.ExpectedVersion), 10, 64)
		if err != nil || version < 1 {
			writeError(c, http.StatusBadRequest, "invalid_request", "expected_version must be a positive integer")
			return
		}
		expected = &version
	}
	var expectedEntry *string
	if input.ExpectedEntryID != nil {
		var id string
		if err := json.Unmarshal(input.ExpectedEntryID, &id); err != nil || id == "" {
			writeError(c, http.StatusBadRequest, "invalid_request", "expected_entry_id must be a nonempty entry identity")
			return
		}
		expectedEntry = &id
	}
	userID, _ := auth.UserID(c)
	progress, err := h.service.UpdateProgress(c.Request.Context(), userID, c.Param("manga_id"), *input.Chapter, expected, expectedEntry)
	if errors.Is(err, db.ErrProgressVersion) {
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{
			"error":   gin.H{"code": "conflict", "message": err.Error()},
			"current": progress,
		})
		return
	}
	if err != nil {
		writeLibraryError(c, err)
		return
	}
	c.JSON(http.StatusOK, progress)
}

func bindLibraryJSON(c *gin.Context, input any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	decoder := json.NewDecoder(c.Request.Body)
	var trailing json.RawMessage
	if err := decoder.Decode(input); err != nil || decoder.Decode(&trailing) != io.EOF {
		writeError(c, http.StatusBadRequest, "invalid_request", "invalid request body")
		return false
	}
	return true
}

func writeLibraryError(c *gin.Context, err error) {
	var invalid library.InvalidRequest
	var catalogErr *library.CatalogError
	switch {
	case errors.As(err, &invalid):
		writeError(c, http.StatusBadRequest, "invalid_request", invalid.Error())
	case errors.Is(err, sql.ErrNoRows):
		writeError(c, http.StatusNotFound, "not_found", "library entry not found")
	case errors.Is(err, db.ErrLibraryDuplicate):
		writeError(c, http.StatusConflict, "conflict", db.ErrLibraryDuplicate.Error())
	case errors.Is(err, db.ErrEntryIdentity):
		writeError(c, http.StatusConflict, "conflict", db.ErrEntryIdentity.Error())
	case errors.As(err, &catalogErr):
		writeGRPCError(c, catalogErr.Err)
	default:
		writeError(c, http.StatusInternalServerError, "internal", "could not process library request")
	}
}
