package service

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/http"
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

// AccountChecker tells whether the account of a source can be used.
type AccountChecker interface {
	Get(ctx context.Context, source string, refresh bool) model.Account
}

// Type definition for the main service
type Streamrip struct {
	queue       *Queue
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

// EnsureTrackForUser is the legacy download route: it puts one job in the
// queue and tells what was done. The job id is the download id.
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

	source := s.cfg.Source
	if exists && isLinkedInt == 1 {
		return &model.DownloadResult{ID: uuid.New().String(), Action: model.ActionNoop}, nil
	}
	if !exists {
		effective, aerr := s.resolveQuality(ctx, source, quality)
		if aerr != nil {
			go s.saveDownloadHistory(ctx, uuid.New().String(), user, source, 0, 0, "failed", string(aerr.Code)+": "+aerr.Message)
			return nil, aerr
		}
		if c, ok := s.runner.(interface{ Check() error }); ok {
			if err := c.Check(); err != nil {
				return nil, err
			}
		}
		quality = int64(effective)
	}

	_, jobs, err := s.queue.Enqueue(ctx, user, source, int(quality), []QueueItem{{ID: songID, ISRC: isrc}})
	if err != nil {
		return nil, err
	}
	job := jobs[0]
	switch job.Action {
	case model.JobNoop:
		return &model.DownloadResult{ID: job.ID, Action: model.ActionNoop}, nil
	case model.JobLink:
		return &model.DownloadResult{ID: job.ID, Action: model.ActionLinked}, nil
	}
	return &model.DownloadResult{ID: job.ID, Action: model.ActionDownloading}, nil
}

// GetDownloadStatus reads the legacy status of a download from its job. A
// queued job is reported as "downloading", the only waiting state the legacy
// web UI knows. Unknown ids give an empty status.
// SetRunner replaces the rip runner (tests).
func (s *Streamrip) SetRunner(r RipRunner) { s.runner = r }

func (s *Streamrip) GetDownloadStatus(id string) (model.DownloadStatus, string) {
	j, err := s.queries.GetDownloadJob(context.Background(), id)
	if err != nil {
		return "", ""
	}
	st := model.DownloadStatus(j.Status)
	if st == model.StatusQueued {
		st = model.StatusDownloading
	}
	return st, j.ErrorMessage.String
}

func (s *Streamrip) GetDownloadErrorCode(id string) string {
	j, err := s.queries.GetDownloadJob(context.Background(), id)
	if err != nil {
		return ""
	}
	return j.ErrorCode.String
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
	if isUnique(err) { // a retried job already has a row: this one gets its own id
		params.ID = uuid.New().String()
		_, err = s.queries.InsertDownloadHistory(ctx, params)
	}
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
