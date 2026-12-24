package service

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"encoding/json"
	"strings"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
	model "github.com/alejandro-bustamante/sancho/server/internal/model"
	"github.com/alejandro-bustamante/sancho/server/internal/redact"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
	"github.com/google/uuid"
)

type deezerTrackSampleResponse struct {
	Preview string `json:"preview"`
}

// Code to handle download's status
type DownloadTracker struct {
	sync.Mutex
	status map[string]model.DownloadStatus
	errs   map[string]string
	codes  map[string]string
}

func NewDownloadTracker() *DownloadTracker {
	return &DownloadTracker{
		status: make(map[string]model.DownloadStatus),
		errs:   make(map[string]string),
		codes:  make(map[string]string),
	}
}

func (dt *DownloadTracker) SetStatus(id string, s model.DownloadStatus) {
	dt.Lock()
	defer dt.Unlock()
	dt.status[id] = s
}

func (dt *DownloadTracker) SetError(id string, code apierr.Code, msg string) {
	dt.Lock()
	defer dt.Unlock()
	dt.errs[id] = msg
	dt.codes[id] = string(code)
	dt.status[id] = model.StatusFailed
}

func (dt *DownloadTracker) Get(id string) (model.DownloadStatus, string) {
	dt.Lock()
	defer dt.Unlock()
	return dt.status[id], dt.errs[id]
}

func (dt *DownloadTracker) Code(id string) string {
	dt.Lock()
	defer dt.Unlock()
	return dt.codes[id]
}

func (dt *DownloadTracker) Delete(id string) {
	dt.Lock()
	defer dt.Unlock()
	delete(dt.status, id)
	delete(dt.errs, id)
	delete(dt.codes, id)
}

// AccountChecker tells whether the account of a source can be used.
type AccountChecker interface {
	Get(ctx context.Context, source string, refresh bool) model.Account
}

// Type definition for the main service
type Streamrip struct {
	tracker     *DownloadTracker
	indexer     *Indexer
	fileManager *FileManager
	queries     *db.Queries

	cfg      config.Config
	runner   RipRunner
	ripCfg   *RipConfig
	creds    *CredentialStore
	accounts AccountChecker
	red      *redact.Redactor

	deezerAPI       string
	httpClient      *http.Client
	searchTimeout   time.Duration
	downloadTimeout time.Duration
}

func NewStreamrip(indexer *Indexer, fileManager *FileManager, queries *db.Queries, cfg config.Config,
	ripCfg *RipConfig, creds *CredentialStore, accounts AccountChecker, red *redact.Redactor) *Streamrip {
	return &Streamrip{
		tracker:         NewDownloadTracker(),
		indexer:         indexer,
		fileManager:     fileManager,
		queries:         queries,
		cfg:             cfg,
		runner:          ExecRunner{},
		ripCfg:          ripCfg,
		creds:           creds,
		accounts:        accounts,
		red:             red,
		deezerAPI:       "https://api.deezer.com",
		httpClient:      &http.Client{Timeout: 10 * time.Second},
		searchTimeout:   60 * time.Second,
		downloadTimeout: 10 * time.Minute,
	}
}

type streamripJSONOutput struct {
	DownloadPath string `json:"downloadPath"`
}

// run executes rip with a per-run config built from the credentials in use
// and removes it afterwards. Credentials never go in the command line.
func (s *Streamrip) run(ctx context.Context, timeout time.Duration, args ...string) (RipResult, error) {
	q, _ := s.creds.Qobuz()
	d, _ := s.creds.Deezer()
	path, cleanup, err := s.ripCfg.Build(q, d)
	if err != nil {
		log.Printf("rip: could not prepare the config file")
		return RipResult{}, apierr.New(apierr.Unavailable, "No se pudo preparar la configuración de rip.")
	}
	defer cleanup()
	if path != "" {
		args = append([]string{"--config-path", path}, args...)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return s.runner.Run(ctx, args...)
}

// ripFailure explains a failed run. Everything taken from rip is redacted
// first, since rip prints its parameters (token included) when login fails.
func (s *Streamrip) ripFailure(source string, res RipResult, fallback string) *apierr.Error {
	text := s.red.Text(res.Stdout + "\n" + res.Stderr)
	if e := classifyRip(source, text); e != nil {
		log.Printf("rip failed: %s", e.Code)
		return e
	}
	log.Printf("rip failed: %s", tail(text, 1000))
	msg := fallback
	if t := tail(text, 300); t != "" {
		msg += " Detalle: " + t
	}
	return apierr.New(apierr.Internal, msg)
}

// resolveQuality validates the quality and checks the account before rip is
// launched. A quality above the plan is lowered to the plan's maximum.
func (s *Streamrip) resolveQuality(ctx context.Context, source string, quality int64) (int, *apierr.Error) {
	lo, hi := qualityRange(source)
	q := int(quality)
	if q < lo || q > hi {
		return 0, invalid(fmt.Sprintf("La calidad debe estar entre %d y %d para %s.", lo, hi, source))
	}
	acc := s.accounts.Get(ctx, source, false)
	switch acc.Status {
	case model.AccountOK:
		if acc.MaxQuality != nil && q > *acc.MaxQuality {
			q = *acc.MaxQuality
		}
	case string(apierr.Unavailable), string(apierr.NotConfigured):
		// Cannot tell, or credentials may come from a rip config this server
		// does not know: let rip try and report what happens.
	default:
		return 0, accountError(acc)
	}
	return q, nil
}

func (s *Streamrip) EnsureTrackForUser(ctx context.Context, songID, user, isrc string, quality int64) (*model.DownloadResult, error) {
	exists, err := s.indexer.IsTrackInLibrary(context.Background(), isrc)
	if err != nil {
		return nil, err
	}
	// Check if already linked
	trackLinkedParams := db.IsTrackLinkedToUserByUsernameAndISRCParams{
		Username: user,
		Isrc:     sql.NullString{String: isrc, Valid: isrc != ""},
	}
	isLinkedInt, err := s.queries.IsTrackLinkedToUserByUsernameAndISRC(context.Background(), trackLinkedParams)
	if err != nil {
		return nil, err
	}
	isLinked := isLinkedInt == 1

	downloadID := uuid.New().String()
	source := s.cfg.Source

	if exists && isLinked {
		return &model.DownloadResult{ID: downloadID, Action: model.ActionNoop}, nil
	} else if exists { // Just get the track info from the db and make the symlink to the apropiate user
		// LinkTrackToUser creates the record for the symlink in the db
		_, err := s.fileManager.LinkTrackToUser(ctx, isrc, user)
		if err != nil {
			return nil, err
		}

		s.tracker.SetStatus(downloadID, model.StatusSuccess)
		track, err := s.queries.SearchTracksByISRC(context.Background(), sql.NullString{String: isrc, Valid: isrc != ""})
		if err != nil && err != sql.ErrNoRows {
			return nil, fmt.Errorf("error searching for the song by ISRC in the DB: %w", err)
		}

		go s.saveDownloadHistory(ctx, downloadID, user, source, track.ID, quality, string(model.StatusSuccess), "")
		return &model.DownloadResult{ID: downloadID, Action: model.ActionLinked}, nil
	}

	effective, aerr := s.resolveQuality(ctx, source, quality)
	if aerr != nil {
		go s.saveDownloadHistory(ctx, downloadID, user, source, 0, 0, "failed", string(aerr.Code)+": "+aerr.Message)
		return nil, aerr
	}
	if c, ok := s.runner.(interface{ Check() error }); ok {
		if err := c.Check(); err != nil {
			return nil, err
		}
	}

	s.tracker.SetStatus(downloadID, model.StatusDownloading)
	time.AfterFunc(15*time.Minute, func() {
		s.tracker.Delete(downloadID)
	})

	args := []string{"--quality", strconv.Itoa(effective), "--no-db", "id", source, "track", songID}
	log.Printf("Executing rip: %v", args)

	// The request context ends when the response is sent.
	ctx = context.Background()
	go func() {
		fail := func(e *apierr.Error) {
			s.tracker.SetError(downloadID, e.Code, e.Message)
			s.saveDownloadHistory(ctx, downloadID, user, source, 0, 0, "failed", string(e.Code)+": "+e.Message)
		}

		res, err := s.run(ctx, s.downloadTimeout, args...)
		if err != nil {
			fail(apierr.As(err))
			return
		}
		if res.ExitCode != 0 {
			fail(s.ripFailure(source, res, "rip terminó con error."))
			return
		}

		// rip can exit 0 without the JSON block when the track is not
		// available; the output then explains why. The path is read from the
		// raw output: redaction could alter it.
		downloadPath, err := extractDownloadPath(res.Stdout)
		if err != nil {
			fail(s.ripFailure(source, res, "rip no devolvió el archivo descargado."))
			return
		}

		s.tracker.SetStatus(downloadID, model.StatusIndexing)

		fileInfo, err := os.Stat(downloadPath)
		if err != nil {
			fail(apierr.New(apierr.Internal, fmt.Sprintf("file not found: %v", err)))
			return
		}

		trackID, err := s.indexer.IndexFile(ctx, fileInfo, downloadPath, user)
		if err != nil {
			fail(apierr.New(apierr.Internal, fmt.Sprintf("indexing error: %v", err)))
			return
		}

		_, err = s.fileManager.LinkTrackToUser(ctx, isrc, user)
		if err != nil {
			fail(apierr.New(apierr.Internal, fmt.Sprintf("symlink error: %v", err)))
			return
		}

		s.tracker.SetStatus(downloadID, model.StatusSuccess)
		s.saveDownloadHistory(ctx, downloadID, user, source, trackID, int64(effective), "success", "")
	}()

	return &model.DownloadResult{ID: downloadID, Action: model.ActionDownloading}, nil
}

func (s *Streamrip) GetDownloadStatus(id string) (model.DownloadStatus, string) {
	return s.tracker.Get(id)
}

func (s *Streamrip) GetDownloadErrorCode(id string) string {
	return s.tracker.Code(id)
}

func extractDownloadPath(output string) (string, error) {
	start := strings.Index(output, "---BEGIN JSON---")
	end := strings.Index(output, "---END JSON---")

	if start == -1 || end == -1 || start >= end {
		return "", fmt.Errorf("could not find JSON delimiters")
	}

	jsonRaw := output[start+len("---BEGIN JSON---") : end]
	jsonRaw = strings.TrimSpace(jsonRaw)

	var parsed streamripJSONOutput
	if err := json.Unmarshal([]byte(jsonRaw), &parsed); err != nil {
		return "", fmt.Errorf("error parsing json block: %w", err)
	}

	if parsed.DownloadPath == "" {
		return "", fmt.Errorf("parsed JSON has empty downloadPath")
	}

	return parsed.DownloadPath, nil
}

func (s *Streamrip) saveDownloadHistory(
	ctx context.Context,
	downloadID, user, source string,
	trackID int64,
	quality int64,
	status string,
	errorMsg string,
) {
	ctx = context.Background()
	userData, err := s.queries.GetUserByUsername(ctx, user)
	if err != nil {
		log.Printf("Could not find the user %s: %v", user, err)
		return
	}

	params := db.InsertDownloadHistoryParams{
		ID:      downloadID,
		UserID:  sql.NullInt64{Int64: userData.ID, Valid: userData.ID > 0},
		Status:  sql.NullString{String: status, Valid: status != ""},
		Service: sql.NullString{String: source, Valid: true},
	}

	if errorMsg != "" {
		params.ErrorMessage = sql.NullString{String: s.red.Text(errorMsg), Valid: true}
		params.CompletedAt = sql.NullTime{Time: time.Now().UTC(), Valid: true}
	}

	if status == "success" {
		params.CompletedAt = sql.NullTime{Time: time.Now().UTC(), Valid: true}
		params.TrackID = sql.NullInt64{Int64: trackID, Valid: true}
		// The table only accepts 0..3 until the migration of the next stage,
		// so Qobuz level 4 is left empty instead of failing the insert.
		params.Quality = sql.NullInt64{Int64: quality, Valid: quality <= 3}
	}

	_, err = s.queries.InsertDownloadHistory(ctx, params)
	if err != nil {
		log.Printf("Error guardando historial de descarga: %v", err)
	}
}

func (s *Streamrip) GetDeezerTrackSample(isrc string) (sampleUrl string, err error) {
	url := fmt.Sprintf("https://api.deezer.com/track/isrc:%s", isrc)

	client := &http.Client{
		Timeout: 10 * time.Second,
	}

	resp, err := client.Get(url)
	if err != nil {
		return "", fmt.Errorf("error making request to Deezer: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("deezer API returned status %d", resp.StatusCode)
	}

	var result deezerTrackSampleResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("error decoding deezer response: %w", err)
	}
	return result.Preview, err
}
