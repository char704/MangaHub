package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/ThanhThien334/MangaHub/internal/auth"
	"github.com/ThanhThien334/MangaHub/internal/db"
	"github.com/ThanhThien334/MangaHub/internal/library"
	"github.com/gin-gonic/gin"
)

type libraryHandler struct{ service *library.Service }

func registerLibraryRoutes(router *gin.Engine, jwtSecret string, service *library.Service) {
	handler := libraryHandler{service: service}
	group := router.Group("/api/library", auth.RequireAuth(jwtSecret))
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
	entry, err := h.service.SetStatus(c.Request.Context(), userID, c.Param("manga_id"), input.Status)
	if err != nil {
		writeLibraryError(c, err)
		return
	}
	c.JSON(http.StatusOK, entry)
}

func (h libraryHandler) delete(c *gin.Context) {
	userID, _ := auth.UserID(c)
	if err := h.service.Delete(c.Request.Context(), userID, c.Param("manga_id")); err != nil {
		writeLibraryError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h libraryHandler) updateProgress(c *gin.Context) {
	var input struct {
		Chapter         *int64          `json:"chapter"`
		ExpectedVersion json.RawMessage `json:"expected_version"`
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
	userID, _ := auth.UserID(c)
	progress, err := h.service.UpdateProgress(c.Request.Context(), userID, c.Param("manga_id"), *input.Chapter, expected)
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
	case errors.As(err, &catalogErr):
		writeGRPCError(c, catalogErr.Err)
	default:
		writeError(c, http.StatusInternalServerError, "internal", "could not process library request")
	}
}
