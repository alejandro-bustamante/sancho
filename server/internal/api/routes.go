package api

import (
	"net/http"
	"path/filepath"
	"strings"

	mdw "github.com/alejandro-bustamante/sancho/server/internal/api/middleware"
	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/gin-gonic/gin"
)

type ProxyHandler interface {
	ProxyCORSHandler(c *gin.Context)
}
type MusicHandler interface {
	DownloadSingleTrack(c *gin.Context)
	SearchTracksByTitle(c *gin.Context)
	GetDownloadStatus(c *gin.Context)
	GetTrackSample(c *gin.Context)
}
type LibraryHandler interface {
	IndexFolder(c *gin.Context)
	GetTracks(c *gin.Context)
	FindTrackInLibrary(c *gin.Context)
	DeleteTrackFromLibrary(c *gin.Context)
	GetUserTracks(c *gin.Context)
	StreamTrack(c *gin.Context)
	GenerateAlbumThumbnails(c *gin.Context)
	GetThumbnailGenerationStatus(c *gin.Context)
}

type UserHandler interface {
	RegisterUser(c *gin.Context)
	DeleteUser(c *gin.Context)
	AuthenticateUser(c *gin.Context)
	UpdateUser(c *gin.Context)
}

// V1Handler serves /api/v1.
type V1Handler interface {
	Health(c *gin.Context)
	OpenAPI(c *gin.Context)
	ListAccounts(c *gin.Context)
	GetAccount(c *gin.Context)
	RefreshAccount(c *gin.Context)
	PutCredentials(c *gin.Context)
	DeleteCredentials(c *gin.Context)
	Search(c *gin.Context)
	PostDownloads(c *gin.Context)
	ListDownloads(c *gin.Context)
	GetDownload(c *gin.Context)
	RetryDownload(c *gin.Context)
	CancelDownload(c *gin.Context)
	GetQueue(c *gin.Context)
	CheckLibrary(c *gin.Context)
	UserTracks(c *gin.Context)
	ListTracks(c *gin.Context)
	GetTrack(c *gin.Context)
	UpgradeTrack(c *gin.Context)
	PostUpgrades(c *gin.Context)
	PostScan(c *gin.Context)
	GetScan(c *gin.Context)
}

// Handlers groups every handler the router needs.
type Handlers struct {
	Proxy   ProxyHandler
	Music   MusicHandler
	Library LibraryHandler
	User    UserHandler
	V1      V1Handler
}

// Options changes how routes are registered.
type Options struct {
	// APIKey, when set, is required on /api and /library (except health).
	APIKey string
	// WebEnabled serves the legacy web UI plus /api/proxy and /api/index.
	WebEnabled   bool
	LibraryPath  string
	FrontendPath string
}

func RegisterRoutes(router *gin.Engine, o Options, h Handlers) {
	// Registered before the CORS middleware: library files never had CORS
	// headers, but they do need the key.
	lib := router.Group("/library", mdw.APIKey(o.APIKey))
	lib.Static("/", o.LibraryPath)

	router.Use(mdw.CORSMiddleware())

	api := router.Group("/api", mdw.APIKey(o.APIKey))
	{
		if o.WebEnabled {
			api.GET("/proxy", h.Proxy.ProxyCORSHandler)
			api.POST("/index", h.Library.IndexFolder)
		}

		api.POST("/downloads", h.Music.DownloadSingleTrack)
		api.GET("/search", h.Music.SearchTracksByTitle)
		api.GET("/downloads/:id/status", h.Music.GetDownloadStatus)
		api.GET("/search/:isrc/sample", h.Music.GetTrackSample)

		api.GET("/tracks", h.Library.GetTracks)
		api.GET("/tracks/search", h.Library.FindTrackInLibrary)
		api.DELETE("/users/:username/tracks/:trackId", h.Library.DeleteTrackFromLibrary)

		api.POST("/library/thumbnails", h.Library.GenerateAlbumThumbnails)
		api.GET("/library/thumbnails/status", h.Library.GetThumbnailGenerationStatus)

		api.GET("/users/:username/tracks", h.Library.GetUserTracks)
		api.GET("/tracks/:trackId/stream", h.Library.StreamTrack)

		api.POST("/users", h.User.RegisterUser)
		api.DELETE("/users", h.User.DeleteUser)
		api.POST("/auth", h.User.AuthenticateUser)
		api.PATCH("/users/:id", h.User.UpdateUser)
	}

	v1 := api.Group("/v1")
	{
		v1.GET("/health", h.V1.Health)
		v1.GET("/openapi.yaml", h.V1.OpenAPI)
		v1.GET("/accounts", h.V1.ListAccounts)
		v1.GET("/accounts/:source", h.V1.GetAccount)
		v1.POST("/accounts/:source/refresh", h.V1.RefreshAccount)
		v1.PUT("/accounts/:source/credentials", h.V1.PutCredentials)
		v1.DELETE("/accounts/:source/credentials", h.V1.DeleteCredentials)
		v1.GET("/search", h.V1.Search)
		v1.POST("/downloads", h.V1.PostDownloads)
		v1.GET("/downloads", h.V1.ListDownloads)
		v1.GET("/downloads/:id", h.V1.GetDownload)
		v1.POST("/downloads/:id/retry", h.V1.RetryDownload)
		v1.DELETE("/downloads/:id", h.V1.CancelDownload)
		v1.GET("/queue", h.V1.GetQueue)
		v1.POST("/library/check", h.V1.CheckLibrary)
		v1.GET("/users/:user/tracks", h.V1.UserTracks)
		v1.GET("/tracks", h.V1.ListTracks)
		v1.POST("/tracks/scan", h.V1.PostScan)
		v1.GET("/tracks/scan", h.V1.GetScan)
		v1.GET("/tracks/:id", h.V1.GetTrack)
		v1.POST("/tracks/:id/upgrade", h.V1.UpgradeTrack)
		v1.POST("/upgrades", h.V1.PostUpgrades)
	}

	registerFallback(router, o)
}

// registerFallback serves the legacy web UI (when enabled) and answers JSON
// 404 for everything else.
func registerFallback(router *gin.Engine, o Options) {
	if o.WebEnabled {
		router.Static("/_app", filepath.Join(o.FrontendPath, "_app"))
		router.StaticFile("/favicon.ico", filepath.Join(o.FrontendPath, "favicon.ico"))
	}
	router.NoRoute(func(c *gin.Context) {
		path := c.Request.URL.Path
		if o.WebEnabled && path != "/api/v1" && !strings.HasPrefix(path, "/api/v1/") {
			// Single page app: every other path gets index.html.
			c.File(filepath.Join(o.FrontendPath, "index.html"))
			return
		}
		e := apierr.New(apierr.NotFound, "Ruta no encontrada.")
		c.JSON(http.StatusNotFound, e.Body())
	})
}
