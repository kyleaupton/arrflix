package indexer

import "time"

// MediaType represents the type of media being searched for.
type MediaType string

const (
	MediaTypeMovie  MediaType = "movie"
	MediaTypeSeries MediaType = "series"
)

// SearchQuery represents a search request to an indexer source.
type SearchQuery struct {
	Query     string
	MediaType MediaType
	Season    *int
	Episode   *int
	Limit     int
}

// SearchResult represents a validated search result from an indexer.
// All required fields are guaranteed to be non-empty after validation.
type SearchResult struct {
	// Identity (required)
	IndexerID   int64
	IndexerName string
	GUID        string

	// Structured identifiers Prowlarr echoes onto a result (parsed from the
	// release or supplied by the indexer). 0 means none was reported; the
	// acquisition gate uses them to verify a result refers to the wanted movie.
	TmdbID int64
	ImdbID int64

	// Required - validated at adapter boundary
	Title       string // MUST be non-empty
	DownloadURL string // MUST be non-empty
	Protocol    string // "torrent" or "usenet"

	// Metadata
	Size         int64
	Seeders      *int
	Leechers     *int
	Age          int64
	AgeHours     float64
	PublishDate  time.Time
	Categories   []string
	Grabs        int
	IndexerFlags []string
}

// IndexerInfo provides information about a configured indexer.
type IndexerInfo struct {
	ID       int64
	Name     string
	Protocol string
	Enabled  bool
}

// SearchResponse is what one IndexerSource.Search returns: the merged results
// from every indexer that answered, and how each searched indexer fared.
type SearchResponse struct {
	Results  []SearchResult
	Outcomes []IndexerOutcome
}

// OutcomeStatus is how one indexer fared in one search.
type OutcomeStatus string

const (
	// OutcomeAnswered: the indexer returned one or more valid results.
	OutcomeAnswered OutcomeStatus = "answered"
	// OutcomeEmpty: the indexer answered with nothing.
	OutcomeEmpty OutcomeStatus = "empty"
	// OutcomeFailed: the request errored or timed out, or the backend recorded a
	// failure for the indexer during the search.
	OutcomeFailed OutcomeStatus = "failed"
	// OutcomeUnavailable: the backend has paused the indexer after earlier
	// failures, so it was not searched.
	OutcomeUnavailable OutcomeStatus = "unavailable"
)

// MaxOutcomeErrorLen caps IndexerOutcome.Error, in characters.
const MaxOutcomeErrorLen = 500

// IndexerOutcome is how one indexer fared in one search.
type IndexerOutcome struct {
	IndexerID   int64
	IndexerName string
	Status      OutcomeStatus
	ResultCount int
	Duration    time.Duration
	// Error is the upstream message, untrusted text capped at
	// MaxOutcomeErrorLen characters. Empty unless Status is failed.
	Error string
}

// Responded reports whether the indexer answered the search, with results or
// without.
func (o IndexerOutcome) Responded() bool {
	return o.Status == OutcomeAnswered || o.Status == OutcomeEmpty
}

// TruncateOutcomeError caps an upstream error message at MaxOutcomeErrorLen
// characters.
func TruncateOutcomeError(msg string) string {
	r := []rune(msg)
	if len(r) <= MaxOutcomeErrorLen {
		return msg
	}
	return string(r[:MaxOutcomeErrorLen])
}
