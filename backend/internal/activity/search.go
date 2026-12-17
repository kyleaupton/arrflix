package activity

import (
	"fmt"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/model"
)

// KindSearchCompleted records an automatic search of a want whose result
// differed from the want's previous search. A repeat of the same result is
// counted on the want and recorded as a search run, not as another event.
const KindSearchCompleted = "search.completed"

// KindSearchRequested records an operator asking for a want to be searched
// now. It is recorded for every accepted request, whatever the search it causes
// then finds; the search itself is recorded as a search run.
const KindSearchRequested = "search.requested"

// Search subject types.
const (
	SubjectWant      model.ActivitySubjectType = "want"
	SubjectMediaItem model.ActivitySubjectType = "media_item"
)

// EvidenceSearchRun is the evidence type of a search.completed event: the
// search_run it summarizes.
const EvidenceSearchRun = "search_run"

// SearchIndexerCounts counts the indexers of one search by how they answered.
type SearchIndexerCounts struct {
	Answered    int `json:"answered"`
	Empty       int `json:"empty"`
	Failed      int `json:"failed"`
	Unavailable int `json:"unavailable"`
}

// SearchCompleted records one search run. The want is the primary subject; the
// media item, the quality profile and, for a season-scoped search, the sibling
// wants it searched for are related. The summary names no title or release:
// the subjects say what was searched.
type SearchCompleted struct {
	RunID            uuid.UUID
	WantID           uuid.UUID
	MediaItemID      uuid.UUID
	QualityProfileID *uuid.UUID
	SiblingWantIDs   []uuid.UUID
	Outcome          model.SearchRunOutcome
	ResultCount      int
	RejectedCount    int
	ExcludedCount    int
	RunnerUpCount    int
	Indexers         SearchIndexerCounts
}

func (SearchCompleted) Kind() string         { return KindSearchCompleted }
func (SearchCompleted) Retention() Retention { return RetentionRoutine }
func (e SearchCompleted) Evidence() *model.EvidenceRef {
	return &model.EvidenceRef{Type: EvidenceSearchRun, ID: ID(e.RunID)}
}

func (e SearchCompleted) Summary() string {
	switch e.Outcome {
	case model.SearchOutcomeGrabbed:
		return fmt.Sprintf("Search grabbed a release from %s", releases(e.ResultCount))
	case model.SearchOutcomeProposed:
		return fmt.Sprintf("Search proposed a release from %s for approval", releases(e.ResultCount))
	case model.SearchOutcomeGrabFailed:
		return fmt.Sprintf("Search picked a release from %s but couldn't send it", releases(e.ResultCount))
	case model.SearchOutcomeNothingAcceptable:
		return fmt.Sprintf("Search found nothing acceptable among %s", releases(e.ResultCount))
	case model.SearchOutcomeNothingFound:
		return "Search found no releases"
	case model.SearchOutcomeIndexersUnavailable:
		return "Search couldn't reach any indexer"
	default:
		return "Search completed"
	}
}

func releases(n int) string {
	if n == 1 {
		return "1 release"
	}
	return fmt.Sprintf("%d releases", n)
}

func (e SearchCompleted) Subjects() []model.ActivitySubject {
	out := []model.ActivitySubject{
		Primary(SubjectWant, ID(e.WantID)),
		Related(SubjectMediaItem, ID(e.MediaItemID)),
	}
	if e.QualityProfileID != nil {
		out = append(out, Related(SubjectQualityProfile, ID(*e.QualityProfileID)))
	}
	for _, id := range e.SiblingWantIDs {
		if id == e.WantID {
			continue
		}
		out = append(out, Related(SubjectWant, ID(id)))
	}
	return out
}

func (e SearchCompleted) Data() any {
	return struct {
		Outcome       model.SearchRunOutcome `json:"outcome"`
		ResultCount   int                    `json:"resultCount"`
		RejectedCount int                    `json:"rejectedCount"`
		ExcludedCount int                    `json:"excludedCount"`
		RunnerUpCount int                    `json:"runnerUpCount"`
		Indexers      SearchIndexerCounts    `json:"indexers"`
	}{e.Outcome, e.ResultCount, e.RejectedCount, e.ExcludedCount, e.RunnerUpCount, e.Indexers}
}

// SearchRequested records an operator asking for a want to be searched now.
// The want is the primary subject and its media item is related. Username is
// who asked, as their username when the request was made; the actor columns
// carry the same person by id.
type SearchRequested struct {
	WantID      uuid.UUID
	MediaItemID uuid.UUID
	Username    string
}

func (SearchRequested) Kind() string                 { return KindSearchRequested }
func (SearchRequested) Retention() Retention         { return RetentionForever }
func (SearchRequested) Evidence() *model.EvidenceRef { return nil }

func (e SearchRequested) Summary() string {
	if e.Username == "" {
		return "A search was requested"
	}
	return fmt.Sprintf("%s asked for a search", e.Username)
}

func (e SearchRequested) Subjects() []model.ActivitySubject {
	return []model.ActivitySubject{
		Primary(SubjectWant, ID(e.WantID)),
		Related(SubjectMediaItem, ID(e.MediaItemID)),
	}
}

func (SearchRequested) Data() any { return nil }

func init() {
	Registered = append(Registered, SearchRequested{
		WantID:      uuid.MustParse("00000000-0000-0000-0000-000000000001"),
		MediaItemID: uuid.MustParse("00000000-0000-0000-0000-000000000002"),
	})
	Registered = append(Registered, SearchCompleted{
		WantID:      uuid.MustParse("00000000-0000-0000-0000-000000000001"),
		MediaItemID: uuid.MustParse("00000000-0000-0000-0000-000000000002"),
		Outcome:     model.SearchOutcomeNothingAcceptable,
	})
}
