package controller

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"

	"github.com/alejandro-bustamante/sancho/server/internal/model"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
	"github.com/gin-gonic/gin"
)

// The structure of the request the client has to pass us
type LibraryIndexRequest struct {
	Path    string `json:"path" binding:"required"`
	User    string `json:"user" binding:"required"`
	Service string `json:"service" binding:"required"`
	Quality int    `json:"quality" binding:"required"`
}

type LibraryHandler struct {
	queries          *db.Queries
	indexerService   Indexer
	fileManager      FileManager
	thumbnailService ThumbnailService
}

func NewLibraryHandler(q *db.Queries, s Indexer, f FileManager, t ThumbnailService) *LibraryHandler {
	return &LibraryHandler{
		queries:          q,
		indexerService:   s,
		fileManager:      f,
		thumbnailService: t,
	}
}

func (h *LibraryHandler) IndexFolder(c *gin.Context) {
	var req LibraryIndexRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "Invalid request",
			"details": err.Error(),
		})
		return
	}

	// Capturamos el path y usuario por si el contexto original se cancela
	path := req.Path
	user := req.User
	service := req.Service
	quality := req.Quality

	// Respondemos inmediatamente
	c.JSON(http.StatusAccepted, gin.H{
		"status":  "Indexing in progress",
		"message": fmt.Sprintf("Indexing of %s started in background for user %s", path, user),
	})

	// Procesamos en segundo plano
	go func() {
		// Usamos contexto vacío para que no se cancele si el cliente desconecta
		ctx := context.Background()

		log.Printf("Indexing folder '%s' for user '%s'...", path, user)
		if err := h.indexerService.IndexFolder(ctx, path, user, service, quality); err != nil {
			log.Printf("[ERROR] Failed indexing folder %s for user %s: %v", path, user, err)
		} else {
			log.Printf("[OK] Indexing completed for folder %s (user: %s)", path, user)
		}
	}()
}

func (h *LibraryHandler) GetTracks(c *gin.Context) {
	user, artist, album := c.Query("user"), c.Query("artist"), c.Query("album")
	below := c.Query("quality_below")
	if user+artist+album+below != "" {
		h.filterTracks(c, user, artist, album, below)
		return
	}

	tracks, err := h.queries.ListTracksByDate(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error while getting the tracks"})
		return
	}
	c.JSON(http.StatusOK, tracks)
}

func (h *LibraryHandler) filterTracks(c *gin.Context, user, artist, album, below string) {
	optional := func(s string) sql.NullString {
		return sql.NullString{String: s, Valid: s != ""}
	}
	params := db.FilterTracksParams{
		Username: optional(user),
		Artist:   optional(artist),
		Album:    optional(album),
	}
	if below != "" {
		level, err := strconv.ParseInt(below, 10, 64)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "quality_below must be a number"})
			return
		}
		params.QualityBelow = sql.NullInt64{Int64: level, Valid: true}
	}

	tracks, err := h.queries.FilterTracks(c.Request.Context(), params)
	if err != nil {
		log.Printf("Error filtering tracks: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error while getting the tracks"})
		return
	}
	c.JSON(http.StatusOK, tracks)
}

type LibraryCheckRequest struct {
	User  string   `json:"user" binding:"required"`
	ISRCs []string `json:"isrcs" binding:"required,max=500"`
}

type LibraryCheckResult struct {
	ISRC    string `json:"isrc"`
	Status  string `json:"status"` // owned, in_library or missing
	TrackID *int64 `json:"track_id"`
}

// CheckLibrary tells which ISRCs the user already has
func (h *LibraryHandler) CheckLibrary(c *gin.Context) {
	var req LibraryCheckRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request", "details": err.Error()})
		return
	}

	ctx := c.Request.Context()
	results := []LibraryCheckResult{}
	for _, isrc := range req.ISRCs {
		result := LibraryCheckResult{ISRC: isrc, Status: "missing"}
		param := sql.NullString{String: isrc, Valid: isrc != ""}

		track, err := h.queries.SearchTracksByISRC(ctx, param)
		if err == nil {
			result.Status = "in_library"
			result.TrackID = &track.ID
			var linked int64
			linked, err = h.queries.IsTrackLinkedToUserByUsernameAndISRC(ctx, db.IsTrackLinkedToUserByUsernameAndISRCParams{
				Username: req.User,
				Isrc:     param,
			})
			if linked == 1 {
				result.Status = "owned"
			}
		}
		if err != nil && err != sql.ErrNoRows {
			log.Printf("Error checking ISRC %s: %v", isrc, err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Error while checking the library"})
			return
		}
		results = append(results, result)
	}
	c.JSON(http.StatusOK, results)
}

type DownloadHistoryEntry struct {
	model.DownloadHistory
	Username string `json:"username,omitempty"`
	Title    string `json:"title,omitempty"`
}

// GetDownloadHistory lists past downloads, newest first
func (h *LibraryHandler) GetDownloadHistory(c *gin.Context) {
	limit, err := strconv.ParseInt(c.DefaultQuery("limit", "50"), 10, 64)
	if err != nil || limit < 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "limit must be a positive number"})
		return
	}
	user, status := c.Query("user"), c.Query("status")

	rows, err := h.queries.ListDownloadHistory(c.Request.Context(), db.ListDownloadHistoryParams{
		Username: sql.NullString{String: user, Valid: user != ""},
		Status:   sql.NullString{String: status, Valid: status != ""},
		MaxRows:  min(limit, 500),
	})
	if err != nil {
		log.Printf("Error listing download history: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error while getting the download history"})
		return
	}

	entries := []DownloadHistoryEntry{}
	for _, row := range rows {
		entries = append(entries, DownloadHistoryEntry{
			DownloadHistory: model.DownloadHistoryFromDB(row.DownloadHistory),
			Username:        row.Username,
			Title:           row.Title,
		})
	}
	c.JSON(http.StatusOK, entries)
}

func (h *LibraryHandler) GetUserTracks(c *gin.Context) {
	username := c.Param("username")

	tracks, err := h.queries.ListTracksByUsername(c.Request.Context(), username)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error getting user tracks"})
		return
	}

	if tracks == nil {
		tracks = []db.ListTracksByUsernameRow{}
	}

	c.JSON(http.StatusOK, tracks)
}

func (h *LibraryHandler) StreamTrack(c *gin.Context) {
	trackIDStr := c.Param("trackId")
	trackID, err := strconv.ParseInt(trackIDStr, 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid track ID"})
		return
	}

	track, err := h.queries.GetTrackByID(c.Request.Context(), trackID)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "track not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to get track"})
		return
	}

	if _, err := os.Stat(track.FilePath); os.IsNotExist(err) {
		log.Printf("File not found for track %d: %s", trackID, track.FilePath)
		c.JSON(http.StatusNotFound, gin.H{"error": "audio file not found"})
		return
	}

	// Gin maneja Content-Type, Content-Length y peticiones de rango (seeking).
	c.File(track.FilePath)
}

func (h *LibraryHandler) FindTrackInLibrary(c *gin.Context) {
	query := c.Query("q")
	if query == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "The parameter 'q' was missing"})
		return
	}

	param := sql.NullString{String: query, Valid: true}
	results, err := h.queries.SearchTracksByTitle(c.Request.Context(), param)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error while searching the tracks"})
		return
	}
	c.JSON(http.StatusOK, results)
}

func (h *LibraryHandler) DeleteTrackFromLibrary(c *gin.Context) {
	username := c.Param("username")
	trackIDStr := c.Param("trackId")

	trackID, err := strconv.ParseInt(trackIDStr, 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": " invalid song ID"})
		return
	}

	ctx := context.Background()
	err = h.fileManager.DeleteTrackForUser(ctx, username, trackID)
	if err != nil {
		log.Printf("Error al eliminar la canción: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "No se pudo eliminar la canción", "details": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Canción eliminada de la librería correctamente"})
}

func (h *LibraryHandler) GenerateAlbumThumbnails(c *gin.Context) {
	h.thumbnailService.GenerateAlbumThumbnails()
	c.JSON(http.StatusAccepted, gin.H{
		"message": "Album thumbnail generation started in the background.",
	})
}

func (h *LibraryHandler) GetThumbnailGenerationStatus(c *gin.Context) {
	isRunning, processed, total, errMsg := h.thumbnailService.GetStatus()
	c.JSON(http.StatusOK, gin.H{
		"isRunning": isRunning,
		"processed": processed,
		"total":     total,
		"error":     errMsg,
	})
}
