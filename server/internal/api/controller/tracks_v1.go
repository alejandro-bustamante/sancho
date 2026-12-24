package controller

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/service"
	"github.com/gin-gonic/gin"
)

// decodeOptionalBody is decodeBody for requests whose body may be empty.
func decodeOptionalBody(c *gin.Context, v any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxJSONBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			e := apierr.New(apierr.InvalidRequest, "El cuerpo es demasiado grande.")
			e.Status = http.StatusRequestEntityTooLarge
			c.JSON(e.Status, e.Body())
			return false
		}
		fail(c, apierr.New(apierr.InvalidRequest, "No se pudo leer el cuerpo."))
		return false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return true
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	return decodeBody(c, v)
}

func trackIDParam(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(c, apierr.New(apierr.NotFound, "Canción no encontrada."))
		return 0, false
	}
	return id, true
}

func nextCursorOrNil(next string) *string {
	if next == "" {
		return nil
	}
	return &next
}

func (h *V1Handler) ListTracks(c *gin.Context) {
	limit, ok := intQuery(c, "limit")
	if !ok {
		return
	}
	f := service.TrackFilter{User: c.Query("user"), ISRC: c.Query("isrc"), Status: c.Query("quality_status"),
		Limit: limit, Cursor: c.Query("cursor")}
	tracks, next, err := h.downloads.ListTracks(c.Request.Context(), f)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"tracks": tracks, "next_cursor": nextCursorOrNil(next)})
}

func (h *V1Handler) GetTrack(c *gin.Context) {
	id, ok := trackIDParam(c)
	if !ok {
		return
	}
	t, err := h.downloads.GetTrack(c.Request.Context(), id)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

// sourceOrDefault validates the source of a request body.
func (h *V1Handler) sourceOrDefault(c *gin.Context, source string) (string, bool) {
	if source == "" {
		return h.defaultSource, true
	}
	if !config.ValidSource(source) {
		fail(c, apierr.New(apierr.InvalidRequest, "source debe ser qobuz o deezer."))
		return "", false
	}
	return source, true
}

type upgradeOneRequest struct {
	Source  string `json:"source"`
	Quality *int   `json:"quality"`
}

func (h *V1Handler) UpgradeTrack(c *gin.Context) {
	id, ok := trackIDParam(c)
	if !ok {
		return
	}
	var req upgradeOneRequest
	if !decodeOptionalBody(c, &req) {
		return
	}
	source, ok := h.sourceOrDefault(c, req.Source)
	if !ok {
		return
	}
	job, err := h.downloads.UpgradeTrack(c.Request.Context(), id, source, req.Quality)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusAccepted, job)
}

type upgradesRequest struct {
	TrackIDs      []int64 `json:"track_ids"`
	QualityStatus string  `json:"quality_status"`
	Source        string  `json:"source"`
	Quality       *int    `json:"quality"`
}

func (h *V1Handler) PostUpgrades(c *gin.Context) {
	var req upgradesRequest
	if !decodeBody(c, &req) {
		return
	}
	source, ok := h.sourceOrDefault(c, req.Source)
	if !ok {
		return
	}
	res, err := h.downloads.UpgradeTracks(c.Request.Context(), service.UpgradeRequest{
		TrackIDs: req.TrackIDs, QualityStatus: req.QualityStatus, Source: source, Quality: req.Quality})
	if err != nil {
		fail(c, err)
		return
	}
	code := http.StatusAccepted
	if len(res.Jobs) == 0 {
		code = http.StatusOK // nothing was queued
	}
	c.JSON(code, res)
}

type scanRequest struct {
	CheckAvailable bool `json:"check_available"`
}

// PostScan starts the scan that reads every file again (read only) and, when
// asked, looks up the best quality Qobuz has.
func (h *V1Handler) PostScan(c *gin.Context) {
	var req scanRequest
	if !decodeOptionalBody(c, &req) {
		return
	}
	st := h.downloads.StartScan(service.ScanOptions{All: true, CheckAvailable: req.CheckAvailable})
	c.JSON(http.StatusAccepted, st)
}

func (h *V1Handler) GetScan(c *gin.Context) {
	c.JSON(http.StatusOK, h.downloads.ScanState())
}
