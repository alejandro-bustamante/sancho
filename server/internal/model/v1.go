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
