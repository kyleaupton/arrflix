package model

import (
	"time"

	"github.com/google/uuid"
)

// SearchRunOutcome is how one automatic search of a want ended.
type SearchRunOutcome string

const (
	// SearchOutcomeGrabbed: a release was picked and sent.
	SearchOutcomeGrabbed SearchRunOutcome = "grabbed"
	// SearchOutcomeProposed: a release was picked and parked as a proposal for
	// a person to approve; nothing was sent.
	SearchOutcomeProposed SearchRunOutcome = "proposed"
	// SearchOutcomeGrabFailed: a release was picked but couldn't be sent, e.g.
	// no default library to route it to. The run's OutcomeDetail says why.
	SearchOutcomeGrabFailed SearchRunOutcome = "grab_failed"
	// SearchOutcomeNothingAcceptable: releases came back, none was picked.
	SearchOutcomeNothingAcceptable SearchRunOutcome = "nothing_acceptable"
	// SearchOutcomeNothingFound: no releases came back.
	SearchOutcomeNothingFound SearchRunOutcome = "nothing_found"
	// SearchOutcomeIndexersUnavailable: no indexer answered.
	SearchOutcomeIndexersUnavailable SearchRunOutcome = "indexers_unavailable"
)

// SearchReleaseVerdict is what a search decided about one release.
type SearchReleaseVerdict string

const (
	// SearchVerdictPicked: the search's choice. Whether it was sent is the
	// run's outcome: grabbed, proposed or grab_failed.
	SearchVerdictPicked   SearchReleaseVerdict = "picked"
	SearchVerdictRunnerUp SearchReleaseVerdict = "runner_up"
	SearchVerdictRejected SearchReleaseVerdict = "rejected"
	SearchVerdictExcluded SearchReleaseVerdict = "excluded"
)

// SearchReleaseStage is the check that rejected or excluded a release.
type SearchReleaseStage string

const (
	// SearchStageRelevance: the release isn't the wanted title or episode.
	SearchStageRelevance SearchReleaseStage = "relevance"
	// SearchStageExclusion: the release is blocklisted for the want.
	SearchStageExclusion SearchReleaseStage = "exclusion"
	// SearchStageQuality: the want's quality profile gated it out.
	SearchStageQuality SearchReleaseStage = "quality"
)

// SearchRunQuery is what a run asked the indexers.
type SearchRunQuery struct {
	Text         string `json:"text"`
	Type         string `json:"type" enum:"movie,series"`
	SeasonScoped bool   `json:"seasonScoped"`
}

// SearchReleaseParsed is what the checks saw in a release's title.
type SearchReleaseParsed struct {
	Resolution   string `json:"resolution,omitempty"`
	Source       string `json:"source,omitempty"`
	Codec        string `json:"codec,omitempty"`
	ReleaseGroup string `json:"releaseGroup,omitempty"`
	// Bin is the quality bin as "source/resolution/modifier".
	Bin string `json:"bin,omitempty"`
	// Season and Episodes are the numbering a series release covers;
	// FullSeason marks a whole-season pack.
	Season     *int  `json:"season,omitempty"`
	Episodes   []int `json:"episodes,omitempty"`
	FullSeason bool  `json:"fullSeason,omitempty"`
}

// SearchRunRelease is one release a search considered and its verdict. Stage,
// Gate and Detail are set for rejected and excluded releases; Score is set for
// releases the quality profile scored.
type SearchRunRelease struct {
	IndexerID   int64                `json:"indexerId"`
	IndexerName string               `json:"indexerName"`
	GUID        string               `json:"guid"`
	Title       string               `json:"title"`
	Size        int64                `json:"size"`
	Protocol    string               `json:"protocol"`
	Grouping    string               `json:"grouping" enum:"single,pack"`
	Parsed      SearchReleaseParsed  `json:"parsed"`
	Verdict     SearchReleaseVerdict `json:"verdict" enum:"picked,runner_up,rejected,excluded"`
	Stage       *SearchReleaseStage  `json:"stage"`
	Gate        *string              `json:"gate"`
	Detail      *string              `json:"detail"`
	Score       *int                 `json:"score"`
}

// SearchRun is one automatic search of a want. SameAsRunID is set when the run
// found exactly what the want's previous run found: its releases are read from
// that run. ReleasesPrunedAt is set once retention deleted the releases.
type SearchRun struct {
	ID               uuid.UUID        `json:"id"`
	WantID           uuid.UUID        `json:"wantId"`
	MediaItemID      uuid.UUID        `json:"mediaItemId"`
	QualityProfileID *uuid.UUID       `json:"qualityProfileId"`
	StartedAt        time.Time        `json:"startedAt"`
	FinishedAt       time.Time        `json:"finishedAt"`
	Query            SearchRunQuery   `json:"query"`
	Outcome          SearchRunOutcome `json:"outcome" enum:"grabbed,proposed,grab_failed,nothing_acceptable,nothing_found,indexers_unavailable"`
	OutcomeDetail    *string          `json:"outcomeDetail"`
	ResultCount      int              `json:"resultCount"`
	RunnerUpCount    int              `json:"runnerUpCount"`
	RejectedCount    int              `json:"rejectedCount"`
	ExcludedCount    int              `json:"excludedCount"`
	SameAsRunID      *uuid.UUID       `json:"sameAsRunId"`
	ReleasesPrunedAt *time.Time       `json:"releasesPrunedAt"`
	// Fingerprint identifies the run's result for collapsing repeats.
	Fingerprint []byte `json:"-"`
}

// IndexerSearchOutcome is how one indexer answered one search.
type IndexerSearchOutcome struct {
	IndexerID   int64   `json:"indexerId"`
	IndexerName string  `json:"indexerName"`
	Status      string  `json:"status" enum:"answered,empty,failed,unavailable"`
	ResultCount int     `json:"resultCount"`
	DurationMs  int     `json:"durationMs"`
	Error       *string `json:"error"`
}

// SearchRunReleases are a run's releases grouped by verdict, best first.
type SearchRunReleases struct {
	Picked   []SearchRunRelease `json:"picked"`
	RunnerUp []SearchRunRelease `json:"runnerUp"`
	Rejected []SearchRunRelease `json:"rejected"`
	Excluded []SearchRunRelease `json:"excluded"`
}

// SearchRunDetail is one run in full. Releases come from ReleasesFromRunID,
// the run itself or the earlier run it repeated. ReleasesExpired is true when
// retention has deleted them.
type SearchRunDetail struct {
	Run               SearchRun              `json:"run"`
	Indexers          []IndexerSearchOutcome `json:"indexers"`
	ReleasesFromRunID uuid.UUID              `json:"releasesFromRunId"`
	ReleasesExpired   bool                   `json:"releasesExpired"`
	Releases          SearchRunReleases      `json:"releases"`
}

// SearchHistorySummary is a want's cumulative search effort. SearchCount,
// FirstSearchedAt and LastSearchedAt count every search and outlive pruning.
// Outcome is the latest run's; UnchangedSince is when the latest result was
// first seen.
type SearchHistorySummary struct {
	SearchCount     int               `json:"searchCount"`
	FirstSearchedAt *time.Time        `json:"firstSearchedAt"`
	LastSearchedAt  *time.Time        `json:"lastSearchedAt"`
	Outcome         *SearchRunOutcome `json:"outcome"`
	UnchangedSince  *time.Time        `json:"unchangedSince"`
}

// SearchHistory is what a want's searches found: the summary, the latest run
// in full, and the runs whose result differed from the run before, newest
// first. NextCursor is empty on the last page of changes.
type SearchHistory struct {
	Summary    SearchHistorySummary `json:"summary"`
	Latest     *SearchRunDetail     `json:"latest"`
	Changes    []SearchRun          `json:"changes"`
	NextCursor string               `json:"nextCursor"`
}

// WantSearchCounters are a want's cumulative search counters.
type WantSearchCounters struct {
	SearchCount     int
	FirstSearchedAt *time.Time
	LastSearchedAt  *time.Time
}
