package httpapi

import (
	"net/http"

	"github.com/ThanhThien334/MangaHub/internal/auth"
	"github.com/ThanhThien334/MangaHub/internal/db"
	"github.com/ThanhThien334/MangaHub/internal/library"
	"github.com/ThanhThien334/MangaHub/internal/udpnotify"
	"github.com/ThanhThien334/MangaHub/proto/catalogpb"
	"github.com/gin-gonic/gin"
)

func NewRouter(store *db.Store, jwtSecret string) *gin.Engine {
	return NewRouterWithCatalog(store, jwtSecret, nil)
}

func NewRouterWithCatalog(store *db.Store, jwtSecret string, catalogClient catalogpb.CatalogClient) *gin.Engine {
	return NewRouterWithNotifier(store, jwtSecret, catalogClient, library.NoopNotifier{})
}

func NewRouterWithNotifier(store *db.Store, jwtSecret string, catalogClient catalogpb.CatalogClient, notifier library.Notifier) *gin.Engine {
	return NewRouterWithRelease(store, jwtSecret, catalogClient, notifier, "", nil)
}

func NewRouterWithRelease(store *db.Store, jwtSecret string, catalogClient catalogpb.CatalogClient, notifier library.Notifier, adminKey string, publish func(udpnotify.Alert)) *gin.Engine {
	router := gin.New()
	router.Use(gin.Recovery())
	router.GET("/api/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok", "service": "api"})
	})

	handler := &authHandler{users: store, secret: jwtSecret}
	router.POST("/api/auth/register", handler.register)
	router.POST("/api/auth/login", handler.login)
	router.GET("/api/me", auth.RequireAuth(jwtSecret), handler.me)
	manga := &mangaHandler{catalog: catalogClient, adminKey: adminKey, publish: publish}
	router.GET("/api/manga", auth.RequireAuth(jwtSecret), manga.search)
	router.GET("/api/manga/:id", auth.RequireAuth(jwtSecret), manga.get)
	router.GET("/api/genres", auth.RequireAuth(jwtSecret), manga.genres)
	router.POST("/api/admin/manga/:id/release", auth.RequireAuth(jwtSecret), manga.release)
	registerLibraryRoutes(router, jwtSecret, library.NewService(store, catalogClient, notifier))
	return router
}
