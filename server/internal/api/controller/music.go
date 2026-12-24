package controller

import (
	"log"
	"net/http"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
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

// legacyQuality is what the web UI has always asked for. The quality field of
// the legacy route is accepted but ignored, so clients that send another
// value keep getting the same files.
const legacyQuality = 2

type DownloadRequest struct {
	// Qobuz song's ids in their json are strings
	ID      string `json:"id" binding:"required"`
	ISRC    string `json:"isrc" binding:"required"`
	User    string `json:"user" binding:"required"`
	Quality int64  `json:"quality" binding:"required"`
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

	log.Printf("Download started for song with Qobuz ID: %s, ISRC: %s", req.ID, req.ISRC)
	result, err := h.streamripService.EnsureTrackForUser(c.Request.Context(), req.ID, req.User, req.ISRC, legacyQuality)
	if err != nil {
		log.Printf("Error downloading and indexing song: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to start download", "details": err.Error(), "code": apierr.As(err).Code})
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

func (h *MusicHandler) SearchTracksByTitle(c *gin.Context) {
	// Obtener el query parameter
	query := c.Query("q")

	// Validar que el parámetro no esté vacío
	if query == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Query parameter 'q' is required"})
		return
	}

	results, err := h.streamripService.Search(c.Request.Context(), "", query, 0)
	if err != nil {
		e := apierr.As(err)
		c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to search the track", "details": e.Message, "code": e.Code})
		return
	}

	preview := model.ToPreviews(results)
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
		resp["code"] = h.streamripService.GetDownloadErrorCode(downloadID)
	}
	c.JSON(http.StatusOK, resp)
}
