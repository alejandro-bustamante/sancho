package util

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/gin-gonic/gin"
)

// APIKey requires the key on every request except OPTIONS and the v1 health
// check. An empty key disables the check.
func APIKey(key string) gin.HandlerFunc {
	want := sha256.Sum256([]byte(key))
	return func(c *gin.Context) {
		if key == "" || c.Request.Method == http.MethodOptions || c.Request.URL.Path == "/api/v1/health" {
			c.Next()
			return
		}
		got := c.GetHeader("X-API-Key")
		if h := c.GetHeader("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
			got = strings.TrimSpace(h[7:])
		}
		have := sha256.Sum256([]byte(got))
		if got != "" && subtle.ConstantTimeCompare(have[:], want[:]) == 1 {
			c.Next()
			return
		}
		e := apierr.New(apierr.Unauthorized, "Falta la clave de la API o no es válida.")
		if strings.HasPrefix(c.Request.URL.Path, "/api/v1/") {
			c.AbortWithStatusJSON(e.Status, e.Body())
			return
		}
		// Legacy routes keep "error" as a string.
		c.AbortWithStatusJSON(e.Status, gin.H{"error": e.Message, "code": e.Code})
	}
}
