package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	maxJSONBody = 256 << 10
	// defaultQuality is what the legacy route has always asked for.
	defaultQuality = 2
)

// decodeBody reads a JSON body into v without echoing it in errors.
func decodeBody(c *gin.Context, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, maxJSONBody))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		if _, err2 := dec.Token(); err2 != io.EOF {
			err = errors.New("trailing data")
		}
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			e := apierr.New(apierr.InvalidRequest, "El cuerpo es demasiado grande.")
			e.Status = http.StatusRequestEntityTooLarge
			c.JSON(e.Status, e.Body())
			return false
		}
		fail(c, apierr.New(apierr.InvalidRequest, "El cuerpo debe ser un JSON válido con los campos esperados."))
		return false
	}
	return true
}

// intQuery reads an optional integer query parameter ("" gives 0).
func intQuery(c *gin.Context, name string) (int, bool) {
	v := c.Query(name)
	if v == "" {
		return 0, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		fail(c, apierr.New(apierr.InvalidRequest, name+" debe ser un entero positivo."))
		return 0, false
	}
	return n, true
}

type downloadItem struct {
	ID   string `json:"id"`
	ISRC string `json:"isrc"`
}

type downloadsRequest struct {
	User    string         `json:"user"`
	Source  string         `json:"source"`
	Quality *int           `json:"quality"`
	Items   []downloadItem `json:"items"`
}

func (h *V1Handler) PostDownloads(c *gin.Context) {
	var req downloadsRequest
	if !decodeBody(c, &req) {
		return
	}
	if req.User == "" {
		fail(c, apierr.New(apierr.InvalidRequest, "Falta el campo 'user'."))
		return
	}
	source := req.Source
	if source == "" {
		source = h.defaultSource
	}
	if !config.ValidSource(source) {
		fail(c, apierr.New(apierr.InvalidRequest, "source debe ser qobuz o deezer."))
		return
	}
	quality := defaultQuality
	if req.Quality != nil {
		quality = *req.Quality
	}
	items := make([]service.QueueItem, len(req.Items))
	for i, it := range req.Items {
		items[i] = service.QueueItem{ID: it.ID, ISRC: it.ISRC}
	}
	batch, jobs, err := h.downloads.Enqueue(c.Request.Context(), req.User, source, quality, items)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"batch_id": batch, "jobs": jobs})
}

func (h *V1Handler) ListDownloads(c *gin.Context) {
	limit, ok := intQuery(c, "limit")
	if !ok {
		return
	}
	f := service.JobFilter{User: c.Query("user"), Status: c.Query("status"), BatchID: c.Query("batch_id"),
		Limit: limit, Cursor: c.Query("cursor")}
	jobs, next, err := h.downloads.ListJobs(c.Request.Context(), f)
	if err != nil {
		fail(c, err)
		return
	}
	var cur *string
	if next != "" {
		cur = &next
	}
	c.JSON(http.StatusOK, gin.H{"jobs": jobs, "next_cursor": cur})
}

func (h *V1Handler) GetDownload(c *gin.Context) {
	j, err := h.downloads.GetJob(c.Request.Context(), c.Param("id"))
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, j)
}

func (h *V1Handler) RetryDownload(c *gin.Context) {
	j, err := h.downloads.RetryJob(c.Request.Context(), c.Param("id"))
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusAccepted, j)
}

func (h *V1Handler) CancelDownload(c *gin.Context) {
	j, err := h.downloads.CancelJob(c.Request.Context(), c.Param("id"))
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, j)
}

func (h *V1Handler) GetQueue(c *gin.Context) {
	st, err := h.downloads.State(c.Request.Context())
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, st)
}

type libraryCheckRequest struct {
	User  string   `json:"user"`
	ISRCs []string `json:"isrcs"`
}

func (h *V1Handler) CheckLibrary(c *gin.Context) {
	var req libraryCheckRequest
	if !decodeBody(c, &req) {
		return
	}
	if req.User == "" {
		fail(c, apierr.New(apierr.InvalidRequest, "Falta el campo 'user'."))
		return
	}
	res, err := h.downloads.CheckLibrary(c.Request.Context(), req.User, req.ISRCs)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"user": req.User, "results": res})
}

func (h *V1Handler) UserTracks(c *gin.Context) {
	limit, ok := intQuery(c, "limit")
	if !ok {
		return
	}
	tracks, next, err := h.downloads.UserTracks(c.Request.Context(), c.Param("user"), limit, c.Query("cursor"))
	if err != nil {
		fail(c, err)
		return
	}
	var cur *string
	if next != "" {
		cur = &next
	}
	c.JSON(http.StatusOK, gin.H{"user": c.Param("user"), "tracks": tracks, "next_cursor": cur})
}
