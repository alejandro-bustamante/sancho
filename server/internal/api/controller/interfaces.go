package controller

import (
	"context"
	"os"

	"github.com/alejandro-bustamante/sancho/server/internal/model"
	"github.com/alejandro-bustamante/sancho/server/internal/service"
)

type Streamrip interface {
	EnsureTrackForUser(ctx context.Context, songID, user, isrc string, quality int64) (*model.DownloadResult, error)
	// Search uses the default source when source is empty and rip's own
	// result limit when limit <= 0. Errors are *apierr.Error.
	Search(ctx context.Context, source, query string, limit int) ([]model.TrackResult, error)
	GetDownloadStatus(downloadID string) (model.DownloadStatus, string)
	GetDownloadErrorCode(downloadID string) string
	GetDeezerTrackSample(isrc string) (sampleUrl string, err error)
}

// Accounts reports and changes the account of each source.
type Accounts interface {
	Get(ctx context.Context, source string, refresh bool) model.Account
	List(ctx context.Context, refresh bool) []model.Account
	SetCredentials(ctx context.Context, source string, in service.CredentialsInput) (model.Account, error)
	ClearCredentials(ctx context.Context, source string) (model.Account, error)
}

// Downloads is the persistent queue and the library views built on it.
type Downloads interface {
	Enqueue(ctx context.Context, user, source string, quality int, items []service.QueueItem) (batchID string, jobs []model.Job, err error)
	ListJobs(ctx context.Context, f service.JobFilter) (jobs []model.Job, nextCursor string, err error)
	GetJob(ctx context.Context, id string) (model.Job, error)
	RetryJob(ctx context.Context, id string) (model.Job, error)
	CancelJob(ctx context.Context, id string) (model.Job, error)
	State(ctx context.Context) (model.QueueState, error)
	Resume(source string)
	CheckLibrary(ctx context.Context, user string, isrcs []string) ([]model.LibraryCheckItem, error)
	UserTracks(ctx context.Context, user string, limit int, cursor string) (tracks []model.LibraryTrack, nextCursor string, err error)
}

type Indexer interface {
	// IndexFolder(ctx context.Context, rootDir, user string) error
	IndexFolder(ctx context.Context, rootDir, user, service string, quality int) error
	IndexFile(ctx context.Context, info os.FileInfo, path, user string) (trackID int64, err error)
}

type FileManager interface {
	LinkTrackToUser(ctx context.Context, isrc, user string) (symlinkPath string, err error)
	DeleteTrackForUser(ctx context.Context, username string, trackID int64) error
}

type ThumbnailService interface {
	GenerateAlbumThumbnails()
	GetStatus() (isRunning bool, processed int, total int, err string)
}
