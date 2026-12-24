package controller

import (
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	"github.com/alejandro-bustamante/sancho/server/internal/service"
	"github.com/gin-gonic/gin"
)

//go:embed openapi.yaml
var openAPISpec []byte

const (
	defaultSearchLimit = 20
	maxSearchLimit     = 50
	maxCredentialsBody = 16 << 10
)

// V1Handler serves the /api/v1 routes.
type V1Handler struct {
	streamrip     Streamrip
	accounts      Accounts
	downloads     Downloads
	defaultSource string
	apiKeySet     bool
	version       string
}

func NewV1Handler(s Streamrip, a Accounts, d Downloads, defaultSource string, apiKeySet bool, version string) *V1Handler {
	return &V1Handler{streamrip: s, accounts: a, downloads: d, defaultSource: defaultSource, apiKeySet: apiKeySet, version: version}
}

func fail(c *gin.Context, err error) {
	e := apierr.As(err)
	c.JSON(e.Status, e.Body())
}

func (h *V1Handler) Health(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok", "version": h.version})
}

func (h *V1Handler) OpenAPI(c *gin.Context) {
	c.Data(http.StatusOK, "application/yaml; charset=utf-8", openAPISpec)
}

// sourceParam returns the source of the path, or writes a 404.
func sourceParam(c *gin.Context) (string, bool) {
	s := c.Param("source")
	if !config.ValidSource(s) {
		fail(c, apierr.New(apierr.NotFound, "Fuente desconocida."))
		return "", false
	}
	return s, true
}

func refreshParam(c *gin.Context) (bool, bool) {
	v := c.Query("refresh")
	if v == "" {
		return false, true
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		fail(c, apierr.New(apierr.InvalidRequest, "refresh debe ser true o false."))
		return false, false
	}
	return b, true
}

func (h *V1Handler) ListAccounts(c *gin.Context) {
	refresh, ok := refreshParam(c)
	if !ok {
		return
	}
	list := h.accounts.List(c.Request.Context(), refresh)
	for _, acc := range list {
		h.resumeIfOK(acc, refresh)
	}
	c.JSON(http.StatusOK, gin.H{"accounts": list})
}

func (h *V1Handler) GetAccount(c *gin.Context) {
	source, ok := sourceParam(c)
	if !ok {
		return
	}
	refresh, ok := refreshParam(c)
	if !ok {
		return
	}
	acc := h.accounts.Get(c.Request.Context(), source, refresh)
	h.resumeIfOK(acc, refresh)
	c.JSON(http.StatusOK, acc)
}

// resumeIfOK wakes a paused queue when a fresh check shows the account works.
func (h *V1Handler) resumeIfOK(acc model.Account, fresh bool) {
	if fresh && acc.CanDownload {
		h.downloads.Resume(acc.Source)
	}
}

func (h *V1Handler) RefreshAccount(c *gin.Context) {
	source, ok := sourceParam(c)
	if !ok {
		return
	}
	acc := h.accounts.Get(c.Request.Context(), source, true)
	h.resumeIfOK(acc, true)
	c.JSON(http.StatusOK, acc)
}

// requireKey rejects credential changes when the API is not protected by a key.
func (h *V1Handler) requireKey(c *gin.Context) bool {
	if h.apiKeySet {
		return true
	}
	fail(c, apierr.New(apierr.APIKeyRequired, "Cambiar credenciales exige tener puesta SANCHO_API_KEY."))
	return false
}

func (h *V1Handler) PutCredentials(c *gin.Context) {
	if !h.requireKey(c) {
		return
	}
	source, ok := sourceParam(c)
	if !ok {
		return
	}
	// The body holds secrets: errors never echo it, and gin's binding errors
	// (which can quote values) are not used.
	var in service.CredentialsInput
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, maxCredentialsBody))
	dec.DisallowUnknownFields()
	err := dec.Decode(&in)
	if err == nil {
		if _, err2 := dec.Token(); err2 != io.EOF {
			err = errors.New("trailing data")
		}
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			e := apierr.New(apierr.InvalidRequest, "El cuerpo es demasiado grande (máximo 16 KB).")
			e.Status = http.StatusRequestEntityTooLarge
			c.JSON(e.Status, e.Body())
			return
		}
		fail(c, apierr.New(apierr.InvalidRequest, "El cuerpo debe ser un JSON válido con los campos de la fuente."))
		return
	}
	acc, err := h.accounts.SetCredentials(c.Request.Context(), source, in)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, acc)
}

func (h *V1Handler) DeleteCredentials(c *gin.Context) {
	if !h.requireKey(c) {
		return
	}
	source, ok := sourceParam(c)
	if !ok {
		return
	}
	acc, err := h.accounts.ClearCredentials(c.Request.Context(), source)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, acc)
}

func (h *V1Handler) Search(c *gin.Context) {
	q := c.Query("q")
	if q == "" {
		fail(c, apierr.New(apierr.InvalidRequest, "Falta el parámetro 'q'."))
		return
	}
	source := c.Query("source")
	if source == "" {
		source = h.defaultSource
	}
	if !config.ValidSource(source) {
		fail(c, apierr.New(apierr.InvalidRequest, "source debe ser qobuz o deezer."))
		return
	}
	limit := defaultSearchLimit
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxSearchLimit {
			fail(c, apierr.New(apierr.InvalidRequest, "limit debe estar entre 1 y 50."))
			return
		}
		limit = n
	}
	results, err := h.streamrip.Search(c.Request.Context(), source, q, limit)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"source": source, "query": q, "count": len(results), "results": results})
}
