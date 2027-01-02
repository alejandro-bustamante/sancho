package controller

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/gin-gonic/gin"
)

var ripConfigMu sync.Mutex

type SourceRequest struct {
	Source string `json:"source" binding:"required"`
}

type CredentialsRequest struct {
	Source string `json:"source" binding:"required"`
	UserID string `json:"user_id"` // qobuz
	Token  string `json:"token"`   // qobuz
	ARL    string `json:"arl"`     // deezer
}

func (h *MusicHandler) GetSource(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"source": config.DefaultSource()})
}

// SetSource changes the default source until the next restart
func (h *MusicHandler) SetSource(c *gin.Context) {
	var req SourceRequest
	if err := c.ShouldBindJSON(&req); err != nil || !config.ValidSource(req.Source) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "source must be qobuz or deezer"})
		return
	}
	config.SetDefaultSource(req.Source)
	c.JSON(http.StatusOK, gin.H{"source": req.Source})
}

// SetCredentials rewrites the streamrip config. Never log the values
func (h *MusicHandler) SetCredentials(c *gin.Context) {
	var req CredentialsRequest
	if err := c.ShouldBindJSON(&req); err != nil || !config.ValidSource(req.Source) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "source must be qobuz or deezer"})
		return
	}

	values := map[string]string{"email_or_userid": req.UserID, "password_or_token": req.Token}
	if req.Source == "deezer" {
		values = map[string]string{"arl": req.ARL}
	}
	for _, v := range values {
		if v == "" || strings.ContainsAny(v, "\r\n") {
			c.JSON(http.StatusBadRequest, gin.H{"error": "qobuz needs user_id and token, deezer needs arl"})
			return
		}
	}

	if err := writeRipConfig(config.RipConfigPath, values); err != nil {
		log.Printf("Error updating credentials for %s: %v", req.Source, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Could not update the streamrip config"})
		return
	}
	log.Printf("credentials updated for %s", req.Source)
	c.JSON(http.StatusOK, gin.H{"message": "credentials updated for " + req.Source})
}

// writeRipConfig replaces the `key = "value"` lines of the given keys
func writeRipConfig(path string, values map[string]string) error {
	ripConfigMu.Lock()
	defer ripConfigMu.Unlock()

	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	lines := strings.Split(string(data), "\n")
	found := 0
	for i, line := range lines {
		key, _, _ := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if value, ok := values[key]; ok {
			lines[i] = fmt.Sprintf(`%s = "%s"`, key, escape.Replace(value))
			found++
		}
	}
	if found != len(values) {
		return fmt.Errorf("missing keys in %s", path)
	}

	// Write aside and rename, so rip never reads a half written file
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
