package api

import (
	mdw "github.com/alejandro-bustamante/sancho/server/internal/api/middleware"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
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
	GetSource(c *gin.Context)
	SetSource(c *gin.Context)
	SetCredentials(c *gin.Context)
	UpgradeTrack(c *gin.Context)
}
type LibraryHandler interface {
	IndexFolder(c *gin.Context)
	GetTracks(c *gin.Context)
	CheckLibrary(c *gin.Context)
	GetDownloadHistory(c *gin.Context)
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

func RegisterRoutes(router *gin.Engine, p ProxyHandler, m MusicHandler, l LibraryHandler, u UserHandler) {
	router.Use(mdw.CORSMiddleware())

	api := router.Group("/api", mdw.APIKeyMiddleware(config.APIKey))
	{
		api.GET("/proxy", p.ProxyCORSHandler)

		api.POST("/downloads", m.DownloadSingleTrack)
		api.GET("/search", m.SearchTracksByTitle)
		api.GET("/downloads", l.GetDownloadHistory)
		api.GET("/downloads/:id/status", m.GetDownloadStatus)
		api.GET("/search/:isrc/sample", m.GetTrackSample)
		api.GET("/source", m.GetSource)
		api.PUT("/source", m.SetSource)
		api.PUT("/credentials", m.SetCredentials)
		api.POST("/tracks/:trackId/upgrade", m.UpgradeTrack)

		api.POST("/index", l.IndexFolder)
		api.GET("/tracks", l.GetTracks)
		api.GET("/tracks/search", l.FindTrackInLibrary)
		api.POST("/library/check", l.CheckLibrary)
		api.DELETE("/users/:username/tracks/:trackId", l.DeleteTrackFromLibrary)

		api.POST("/library/thumbnails", l.GenerateAlbumThumbnails)
		api.GET("/library/thumbnails/status", l.GetThumbnailGenerationStatus)

		api.GET("/users/:username/tracks", l.GetUserTracks)
		api.GET("/tracks/:trackId/stream", l.StreamTrack)

		api.POST("/users", u.RegisterUser)
		api.DELETE("/users", u.DeleteUser)
		api.POST("/auth", u.AuthenticateUser)
		api.PATCH("/users/:id", u.UpdateUser)
	}
}
