package controller

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	"github.com/gin-gonic/gin"
)

type MusicHandler struct {
	streamripService   Streamrip
	indexerService     Indexer
	fileManagerService FileManager
}

func NewMusicHandler(s Streamrip, x Indexer, f FileManager) *MusicHandler {
	return &MusicHandler{
		streamripService:   s,
		indexerService:     x,
		fileManagerService: f,
	}
}

type DownloadRequest struct {
	// Qobuz song's ids in their json are strings
	ID      string `json:"id" binding:"required"`
	ISRC    string `json:"isrc" binding:"required"`
	User    string `json:"user" binding:"required"`
	Quality int64  `json:"quality" binding:"required"`
	Source  string `json:"source"` // optional: qobuz or deezer
}

// pickSource returns the requested source, or the default one when empty
func pickSource(source string) (string, bool) {
	if source == "" {
		return config.DefaultSource(), true
	}
	return source, config.ValidSource(source)
}

type SearchRequest struct {
	Service   string `json:"service" binding:"required"`
	MediaType string `json:"media_type" binding:"required"`
	Query     string `json:"query" binding:"required"`
}

type TrackSampleRequest struct {
	ISRC string `json:"isrc" binding:"required"`
}

func (h *MusicHandler) DownloadSingleTrack(c *gin.Context) {
	var req DownloadRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request", "details": err.Error()})
		return
	}

	source, ok := pickSource(req.Source)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "source must be qobuz or deezer"})
		return
	}

	log.Printf("Download started for song with %s ID: %s, ISRC: %s", source, req.ID, req.ISRC)
	result, err := h.streamripService.EnsureTrackForUser(c.Request.Context(), req.ID, req.User, req.ISRC, source, req.Quality)
	if err != nil {
		log.Printf("Error downloading and indexing song: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to start download", "details": err.Error()})
		return
	}
	switch result.Action {
	case model.ActionNoop:
		c.JSON(http.StatusOK, gin.H{
			"downloadId": result.ID,
			"status":     "exists",
			"message":    "The song is already in your account.",
		})
	case model.ActionLinked:
		c.JSON(http.StatusAccepted, gin.H{
			"downloadId": result.ID,
			"status":     "linking",
			"message":    "The song was already downloaded. Linking to your account.",
		})
	case model.ActionDownloading:
		c.JSON(http.StatusAccepted, gin.H{
			"downloadId": result.ID,
			"status":     "downloading",
			"message":    "Download has started. You can track it with the download ID.",
		})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "Unknown action returned by the server.",
		})
	}
}

type UpgradeRequest struct {
	ID     string `json:"id" binding:"required"` // id from /api/search
	Source string `json:"source"`
}

// UpgradeTrack replaces a track's file with a better quality one
func (h *MusicHandler) UpgradeTrack(c *gin.Context) {
	trackID, err := strconv.ParseInt(c.Param("trackId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid track ID"})
		return
	}
	var req UpgradeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request", "details": err.Error()})
		return
	}
	source, ok := pickSource(req.Source)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "source must be qobuz or deezer"})
		return
	}

	downloadID, err := h.streamripService.UpgradeTrack(c.Request.Context(), trackID, req.ID, source)
	if errors.Is(err, sql.ErrNoRows) {
		c.JSON(http.StatusNotFound, gin.H{"error": "track not found"})
		return
	}
	if err != nil {
		log.Printf("Error starting upgrade: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to start upgrade"})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"downloadId": downloadID, "status": "downloading"})
}

func (h *MusicHandler) SearchTracksByTitle(c *gin.Context) {
	// Obtener el query parameter
	query := c.Query("q")

	// Validar que el parámetro no esté vacío
	if query == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Query parameter 'q' is required"})
		return
	}

	source, ok := pickSource(c.Query("source"))
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "source must be qobuz or deezer"})
		return
	}

	results, err := h.streamripService.SearchSong(source, "track", query)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to search the track", "details": err.Error()})
		return
	}

	preview := model.MapToTrackPreviews(results)
	c.JSON(http.StatusOK, gin.H{
		"message": "Búsqueda completada",
		"results": preview,
	})
}

func (h *MusicHandler) GetTrackSample(c *gin.Context) {
	isrc := c.Param("isrc")
	sample_url, err := h.streamripService.GetDeezerTrackSample(isrc)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to find the track's sample audio", "details": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message":    "Búsqueda completada",
		"sample_url": sample_url,
	})
}

// func (h *MusicHandler) SearchTracksDeezer(c *gin.Context) {
// 	var req SearchTrackRequest
// 	if err := c.ShouldBindJSON(&req); err != nil {
// 		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request", "details": err.Error()})
// 		return
// 	}

// 	query := url.QueryEscape(req.Title)
// 	deezerURL := "https://api.deezer.com/search?q=" + query

// 	resp, err := http.Get(deezerURL)
// 	if err != nil {
// 		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch from Deezer", "details": err.Error()})
// 		return
// 	}
// 	defer resp.Body.Close()

// 	if resp.StatusCode != http.StatusOK {
// 		c.JSON(http.StatusBadGateway, gin.H{"error": "Deezer API returned non-200", "status": resp.Status})
// 		return
// 	}

// 	var deezerResp model.DeezerSearchResponse
// 	if err := json.NewDecoder(resp.Body).Decode(&deezerResp); err != nil {
// 		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to parse Deezer response", "details": err.Error()})
// 		return
// 	}

// 	c.JSON(http.StatusOK, gin.H{
// 		"message": "Resultados de Deezer",
// 		"results": deezerResp.Data,
// 	})
// }

func (h *MusicHandler) GetDownloadStatus(c *gin.Context) {
	downloadID := c.Param("id")
	status, errMsg := h.streamripService.GetDownloadStatus(downloadID)

	resp := gin.H{"downloadId": downloadID, "status": status}
	if status == model.StatusFailed {
		resp["error"] = errMsg
	}
	c.JSON(http.StatusOK, resp)
}
