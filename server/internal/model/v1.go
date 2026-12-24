package model

import "time"

// TrackResult is a normalized search result, the same for every source.
// Fields that are not known are null.
type TrackResult struct {
	Source        string  `json:"source"`
	ID            string  `json:"id"`
	Title         string  `json:"title"`
	Artist        string  `json:"artist"`
	Album         string  `json:"album"`
	Duration      int     `json:"duration"`
	ISRC          *string `json:"isrc"`
	Image         *string `json:"image"`
	MaxQuality    *int    `json:"max_quality"`
	MaxBitDepth   *int    `json:"max_bit_depth"`
	MaxSampleRate *int    `json:"max_sample_rate"`
}

// ToPreviews maps normalized results to the legacy search response.
func ToPreviews(results []TrackResult) []TrackPreview {
	previews := make([]TrackPreview, 0, len(results))
	for _, r := range results {
		p := TrackPreview{
			Title:    r.Title,
			Artist:   r.Artist,
			Album:    r.Album,
			Duration: r.Duration,
			TrackID:  r.ID,
			Source:   r.Source,
		}
		if r.Image != nil {
			p.Image = *r.Image
		}
		if r.ISRC != nil {
			p.ISRC = *r.ISRC
		}
		previews = append(previews, p)
	}
	return previews
}

// AccountOK is the only account status that allows searching and downloading.
// Every other status matches an API error code.
const AccountOK = "ok"

// Where the credentials in use come from.
const (
	CredsSaved = "saved"
	CredsEnv   = "env"
	CredsNone  = "none"
)

// Account is the state of the account of one source. Credentials are never
// part of it.
type Account struct {
	Source             string    `json:"source"`
	Status             string    `json:"status"`
	CanSearch          bool      `json:"can_search"`
	CanDownload        bool      `json:"can_download"`
	Plan               *string   `json:"plan"`
	MaxQuality         *int      `json:"max_quality"`
	SubscriptionEndsAt *string   `json:"subscription_ends_at"`
	CheckedAt          time.Time `json:"checked_at"`
	CredentialsSource  string    `json:"credentials_source"`
	Message            string    `json:"message"`
}

// Job actions.
const (
	JobDownload = "download"
	JobLink     = "link"
	JobNoop     = "noop"
)

// Job is a download job of the persistent queue.
type Job struct {
	ID            string     `json:"id"`
	User          string     `json:"user"`
	Source        string     `json:"source"`
	SourceTrackID string     `json:"source_track_id"`
	ISRC          string     `json:"isrc"`
	Quality       int        `json:"quality"`
	Status        string     `json:"status"`
	Action        string     `json:"action"`
	Attempts      int        `json:"attempts"`
	MaxAttempts   int        `json:"max_attempts"`
	ErrorCode     *string    `json:"error_code"`
	ErrorMessage  *string    `json:"error_message"`
	Warning       *string    `json:"warning"`
	TrackID       *int64     `json:"track_id"`
	BatchID       *string    `json:"batch_id"`
	CreatedAt     time.Time  `json:"created_at"`
	StartedAt     *time.Time `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// SourceQueue is the state of the queue for one source.
type SourceQueue struct {
	Source  string     `json:"source"`
	Paused  bool       `json:"paused"`
	Reason  *string    `json:"reason"`
	Message *string    `json:"message"`
	Since   *time.Time `json:"since"`
	Queued  int64      `json:"queued"`
}

// QueueState is the body of GET /queue.
type QueueState struct {
	Sources []SourceQueue `json:"sources"`
	Current *Job          `json:"current"`
	Queued  int64         `json:"queued"`
}

// Library states returned by POST /library/check.
const (
	LibOwned     = "owned"
	LibInLibrary = "in_library"
	LibQueued    = "queued"
	LibMissing   = "missing"
)

// LibraryCheckItem is the state of one ISRC for one user.
type LibraryCheckItem struct {
	ISRC    string `json:"isrc"`
	State   string `json:"state"`
	TrackID *int64 `json:"track_id"`
}

// LibraryTrack is a track of a user, with plain JSON types.
type LibraryTrack struct {
	ID         int64     `json:"id"`
	Title      string    `json:"title"`
	Artist     *string   `json:"artist"`
	Album      *string   `json:"album"`
	ISRC       *string   `json:"isrc"`
	DurationMS *int64    `json:"duration_ms"`
	SampleRate *int64    `json:"sample_rate"`
	Bitrate    *int64    `json:"bitrate"`
	Channels   *int64    `json:"channels"`
	FileSize   *int64    `json:"file_size"`
	LinkedAt   time.Time `json:"linked_at"`
}
