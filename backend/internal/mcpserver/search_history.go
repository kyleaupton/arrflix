package mcpserver

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/authz"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
)

const (
	defaultReleasePage = 20
	maxReleasePage     = 100
)

const getSearchHistoryDescription = `Returns what a want's automatic searches found, and why each release was or wasn't picked. Use it to answer "why isn't this downloading?". Take the want's id from get_title, which lists a title's wants.

It returns:
- summary: how many searches ran, the first and last, the latest outcome, and since when the result has been the same.
- search: the latest search (or the one runId names) with its query and outcome, how each indexer answered, and the releases it considered. Releases come picked first, then runners-up, rejected and excluded, 20 at a time. totals counts every release of the search by verdict, and rejections counts every rejected or excluded release by the check (stage) and gate that turned it away. When releases.next is set, pass its runId and releaseOffset to read the next page of the same search. releases.expired means retention deleted the releases; the search still happened.
- changes: the searches whose result differed from the search before, newest first. Pass one's id as runId to read it in full, and nextCursor as cursor for older ones.

Example: {"wantId": "…"}, then {"wantId": "…", "runId": "…", "releaseOffset": 20}`

type getSearchHistoryInput struct {
	WantID        uuid.UUID  `json:"wantId" jsonschema:"From get_title's wants"`
	RunID         *uuid.UUID `json:"runId,omitempty" jsonschema:"A search of this want to read instead of the latest: an id from changes, or releases.next"`
	ReleaseOffset int        `json:"releaseOffset,omitempty" jsonschema:"Releases to skip, from releases.next"`
	ReleaseLimit  int        `json:"releaseLimit,omitempty" jsonschema:"20 by default, at most 100"`
	Cursor        string     `json:"cursor,omitempty" jsonschema:"nextCursor from a previous result, for older changes"`
}

type searchSummaryView struct {
	SearchCount     int        `json:"searchCount" jsonschema:"Every search of the want, including ones whose details retention deleted"`
	FirstSearchedAt *time.Time `json:"firstSearchedAt"`
	LastSearchedAt  *time.Time `json:"lastSearchedAt"`
	LatestOutcome   *string    `json:"latestOutcome" jsonschema:"The latest search's outcome; null when never searched"`
	UnchangedSince  *time.Time `json:"unchangedSince" jsonschema:"When the latest result was first found"`
}

type searchQueryView struct {
	Text         Untrusted `json:"text" jsonschema:"What was asked of the indexers, built from the title"`
	Type         string    `json:"type"`
	SeasonScoped bool      `json:"seasonScoped" jsonschema:"Whether a whole season was searched for, to find season packs"`
}

type searchRunView struct {
	ID             string          `json:"id"`
	StartedAt      time.Time       `json:"startedAt"`
	FinishedAt     time.Time       `json:"finishedAt"`
	Query          searchQueryView `json:"query"`
	Outcome        string          `json:"outcome" jsonschema:"grabbed, proposed (awaits approval), grab_failed (picked but not sent), nothing_acceptable, nothing_found or indexers_unavailable"`
	OutcomeDetail  Untrusted       `json:"outcomeDetail,omitempty" jsonschema:"Why a grab failed"`
	ResultCount    int             `json:"resultCount" jsonschema:"Releases the indexers returned"`
	QualityProfile *ref            `json:"qualityProfile,omitempty" jsonschema:"The profile the search judged by. Absent when the token can't read rules, or the profile was deleted"`
	RepeatOf       *string         `json:"repeatOf,omitempty" jsonschema:"Set when the search found exactly what the one before found: the search whose releases it shows"`
}

type indexerRef struct {
	ID   int64     `json:"id"`
	Name Untrusted `json:"name"`
}

type indexerAnswerView struct {
	Indexer     indexerRef `json:"indexer"`
	Status      string     `json:"status" jsonschema:"answered, empty, failed or unavailable"`
	ResultCount int        `json:"resultCount"`
	DurationMs  int        `json:"durationMs"`
	Error       Untrusted  `json:"error,omitempty"`
}

type releaseQualityView struct {
	Resolution   string    `json:"resolution,omitempty"`
	Source       string    `json:"source,omitempty"`
	Codec        string    `json:"codec,omitempty"`
	Bin          string    `json:"bin,omitempty" jsonschema:"The quality bin, as source/resolution/modifier"`
	ReleaseGroup Untrusted `json:"releaseGroup,omitempty"`
	Season       *int      `json:"season,omitempty"`
	Episodes     []int     `json:"episodes,omitempty"`
	FullSeason   bool      `json:"fullSeason,omitempty"`
}

type searchReleaseView struct {
	Title    Untrusted          `json:"title" jsonschema:"Release name"`
	Indexer  indexerRef         `json:"indexer"`
	Size     int64              `json:"size" jsonschema:"Bytes"`
	Grouping string             `json:"grouping" jsonschema:"single, or pack for a release covering several episodes"`
	Quality  releaseQualityView `json:"quality" jsonschema:"What the checks parsed from the name"`
	Verdict  string             `json:"verdict" jsonschema:"picked, runner_up, rejected or excluded"`
	Score    *int               `json:"score,omitempty" jsonschema:"The quality profile's score, for releases it scored"`
	Stage    string             `json:"stage,omitempty" jsonschema:"The check that rejected or excluded it: relevance (not the wanted title or episode), exclusion (blocklisted for this want) or quality"`
	Gate     string             `json:"gate,omitempty" jsonschema:"The gate of that check"`
	Reason   Untrusted          `json:"reason,omitempty"`
}

type verdictTotals struct {
	Picked   int `json:"picked"`
	RunnerUp int `json:"runnerUp"`
	Rejected int `json:"rejected"`
	Excluded int `json:"excluded"`
}

type rejectionCount struct {
	Stage string `json:"stage"`
	Gate  string `json:"gate"`
	Count int    `json:"count"`
}

type releasePage struct {
	RunID         string `json:"runId"`
	ReleaseOffset int    `json:"releaseOffset"`
}

type searchReleasesView struct {
	RunID      string              `json:"runId" jsonschema:"The search these releases are for; pass it as runId to page through them"`
	FromRunID  string              `json:"fromRunId" jsonschema:"The search that recorded them: an earlier one when this search repeated it"`
	Expired    bool                `json:"expired" jsonschema:"Retention deleted the releases. The search still considered them; the counts on the search remain."`
	Totals     *verdictTotals      `json:"totals,omitempty" jsonschema:"Releases of the whole search, by verdict"`
	Rejections []rejectionCount    `json:"rejections" jsonschema:"Rejected and excluded releases of the whole search, by check and gate, most first"`
	Offset     int                 `json:"offset"`
	Items      []searchReleaseView `json:"items"`
	Next       *releasePage        `json:"next,omitempty" jsonschema:"The arguments for the next page, when there are more releases"`
}

type searchDetailView struct {
	searchRunView
	Indexers []indexerAnswerView `json:"indexers" jsonschema:"How each indexer answered"`
	Releases searchReleasesView  `json:"releases"`
}

type searchHistoryView struct {
	Summary    searchSummaryView `json:"summary"`
	Search     *searchDetailView `json:"search" jsonschema:"Null when the want was never searched"`
	Changes    []searchRunView   `json:"changes" jsonschema:"Searches whose result differed from the search before, newest first"`
	NextCursor string            `json:"nextCursor,omitempty" jsonschema:"Pass as cursor for older changes"`
}

func (s *server) addSearchHistoryTools() {
	addTool(s, "get_search_history", "Get a want's search history", getSearchHistoryDescription, s.getSearchHistory)
}

func (s *server) getSearchHistory(ctx context.Context, in getSearchHistoryInput) (searchHistoryView, error) {
	const op = "mcpserver.getSearchHistory"
	var fields []apperrors.FieldError
	if in.ReleaseOffset < 0 {
		fields = append(fields, apperrors.Field("releaseOffset", "must not be negative"))
	}
	if in.ReleaseLimit < 0 || in.ReleaseLimit > maxReleasePage {
		fields = append(fields, apperrors.Field("releaseLimit", "must be between 1 and 100"))
	}
	if len(fields) > 0 {
		return searchHistoryView{}, apperrors.Validation("invalid search history request", fields...).Op(op)
	}
	limit := cmp.Or(in.ReleaseLimit, defaultReleasePage)

	history, err := s.services.SearchHistory.History(ctx, in.WantID, in.Cursor)
	if err != nil {
		return searchHistoryView{}, withHint(err, "get_title lists a title's wants with their ids")
	}
	detail := history.Latest
	if in.RunID != nil {
		run, err := s.services.SearchHistory.RunOfWant(ctx, in.WantID, *in.RunID)
		if err != nil {
			return searchHistoryView{}, withHint(err, "changes in this tool's result lists the want's searches")
		}
		detail = &run
	}

	profiles, err := s.profileNames(ctx)
	if err != nil {
		return searchHistoryView{}, err
	}
	out := searchHistoryView{
		Summary: searchSummaryView{
			SearchCount:     history.Summary.SearchCount,
			FirstSearchedAt: history.Summary.FirstSearchedAt,
			LastSearchedAt:  history.Summary.LastSearchedAt,
			UnchangedSince:  history.Summary.UnchangedSince,
		},
		Changes:    make([]searchRunView, len(history.Changes)),
		NextCursor: history.NextCursor,
	}
	if o := history.Summary.Outcome; o != nil {
		outcome := string(*o)
		out.Summary.LatestOutcome = &outcome
	}
	for i, run := range history.Changes {
		out.Changes[i] = viewSearchRun(run, profiles)
	}
	if detail != nil {
		v := viewSearchDetail(*detail, profiles, in.ReleaseOffset, limit)
		out.Search = &v
	}
	return out, nil
}

// profileNames names quality profiles when the token can read rules, as REST
// would. It is nil otherwise.
func (s *server) profileNames(ctx context.Context) (map[uuid.UUID]string, error) {
	held, err := s.heldKeys(ctx)
	if err != nil || !held[authz.AdminRulesRead] {
		return nil, err
	}
	list, err := s.services.QualityProfiles.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	return namesOf(list, func(p model.QualityProfile) (uuid.UUID, string) { return p.ID, p.Name }), nil
}

func viewSearchRun(run model.SearchRun, profiles map[uuid.UUID]string) searchRunView {
	v := searchRunView{
		ID: run.ID.String(), StartedAt: run.StartedAt, FinishedAt: run.FinishedAt,
		Query:         searchQueryView{Text: untrusted(run.Query.Text, maxName), Type: run.Query.Type, SeasonScoped: run.Query.SeasonScoped},
		Outcome:       string(run.Outcome),
		OutcomeDetail: untrustedPtr(run.OutcomeDetail, maxUpstreamMessage),
		ResultCount:   run.ResultCount,
	}
	if profiles != nil && run.QualityProfileID != nil {
		if _, ok := profiles[*run.QualityProfileID]; ok {
			v.QualityProfile = refTo(run.QualityProfileID, profiles)
		}
	}
	if run.SameAsRunID != nil {
		id := run.SameAsRunID.String()
		v.RepeatOf = &id
	}
	return v
}

// viewSearchDetail returns one search with a page of its releases. Totals and
// rejection counts cover every release of the search, not just the page.
func viewSearchDetail(d model.SearchRunDetail, profiles map[uuid.UUID]string, offset, limit int) searchDetailView {
	v := searchDetailView{
		searchRunView: viewSearchRun(d.Run, profiles),
		Indexers:      make([]indexerAnswerView, len(d.Indexers)),
		Releases: searchReleasesView{
			RunID: d.Run.ID.String(), FromRunID: d.ReleasesFromRunID.String(), Expired: d.ReleasesExpired,
			Rejections: []rejectionCount{}, Offset: offset, Items: []searchReleaseView{},
		},
	}
	for i, o := range d.Indexers {
		v.Indexers[i] = indexerAnswerView{
			Indexer: indexerRef{ID: o.IndexerID, Name: untrusted(o.IndexerName, maxName)},
			Status:  o.Status, ResultCount: o.ResultCount, DurationMs: o.DurationMs,
			Error: untrustedPtr(o.Error, maxUpstreamMessage),
		}
	}
	if d.ReleasesExpired {
		return v
	}

	r := d.Releases
	v.Releases.Totals = &verdictTotals{Picked: len(r.Picked), RunnerUp: len(r.RunnerUp), Rejected: len(r.Rejected), Excluded: len(r.Excluded)}
	all := slices.Concat(r.Picked, r.RunnerUp, r.Rejected, r.Excluded)
	v.Releases.Rejections = countRejections(all)
	if offset < len(all) {
		end := min(offset+limit, len(all))
		for _, rel := range all[offset:end] {
			v.Releases.Items = append(v.Releases.Items, viewSearchRelease(rel))
		}
		if end < len(all) {
			v.Releases.Next = &releasePage{RunID: d.Run.ID.String(), ReleaseOffset: end}
		}
	}
	return v
}

// countRejections counts rejected and excluded releases by their recorded
// stage and gate. The reason text isn't a key: it can differ per release.
func countRejections(releases []model.SearchRunRelease) []rejectionCount {
	out := []rejectionCount{}
	for _, rel := range releases {
		if rel.Verdict != model.SearchVerdictRejected && rel.Verdict != model.SearchVerdictExcluded {
			continue
		}
		stage, gate := "", ""
		if rel.Stage != nil {
			stage = string(*rel.Stage)
		}
		if rel.Gate != nil {
			gate = *rel.Gate
		}
		i := slices.IndexFunc(out, func(c rejectionCount) bool { return c.Stage == stage && c.Gate == gate })
		if i < 0 {
			i = len(out)
			out = append(out, rejectionCount{Stage: stage, Gate: gate})
		}
		out[i].Count++
	}
	slices.SortStableFunc(out, func(a, b rejectionCount) int {
		return cmp.Or(b.Count-a.Count, cmp.Compare(a.Stage, b.Stage), cmp.Compare(a.Gate, b.Gate))
	})
	return out
}

// viewSearchRelease leaves out the release's guid, which can be an indexer
// link carrying its API key.
func viewSearchRelease(rel model.SearchRunRelease) searchReleaseView {
	v := searchReleaseView{
		Title:    untrusted(rel.Title, maxName),
		Indexer:  indexerRef{ID: rel.IndexerID, Name: untrusted(rel.IndexerName, maxName)},
		Size:     rel.Size,
		Grouping: rel.Grouping,
		Quality: releaseQualityView{
			Resolution: rel.Parsed.Resolution, Source: rel.Parsed.Source, Codec: rel.Parsed.Codec, Bin: rel.Parsed.Bin,
			ReleaseGroup: untrusted(rel.Parsed.ReleaseGroup, maxName),
			Season:       rel.Parsed.Season, Episodes: rel.Parsed.Episodes, FullSeason: rel.Parsed.FullSeason,
		},
		Verdict: string(rel.Verdict),
		Score:   rel.Score,
		Reason:  untrustedPtr(rel.Detail, maxUpstreamMessage),
	}
	if rel.Stage != nil {
		v.Stage = string(*rel.Stage)
	}
	if rel.Gate != nil {
		v.Gate = *rel.Gate
	}
	return v
}
