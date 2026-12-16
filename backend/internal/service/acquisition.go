package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/indexer"
	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/metadata"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
	"github.com/kyleaupton/arrflix/internal/qualityprofile"
	"github.com/kyleaupton/arrflix/internal/repo"
)

// AcquisitionService owns the autonomous front-half of acquisition: turning a
// claimed want into a download_job. It searches indexers, picks a release
// (stubbed in Phase 2), routes it, and creates the job — transitioning the want
// to 'grabbed'. The AcquisitionWorker drives it; the existing DownloadWorker
// then picks up the created job.
//
// It bypasses DownloadCandidatesService's interactive guid-cache: the
// autonomous flow searches and enqueues in one pass, so caching the chosen
// SearchResult between calls buys nothing.
type AcquisitionService struct {
	repo      *repo.Repository
	log       *logger.Logger
	search    *SearchService
	routing   *RoutingService
	quality   *QualityProfileService
	proposals *ProposalService
	history   *SearchHistoryService
}

// NewAcquisitionService creates a new acquisition service. source and routingSvc
// are the same instances DownloadCandidatesService holds; qualitySvc supplies the
// gate→score→pick engine keyed off the want's quality_profile_id; proposalsSvc is
// where a propose-segment want's pick is parked instead of grabbed.
func NewAcquisitionService(r *repo.Repository, l *logger.Logger, source indexer.IndexerSource, routingSvc *RoutingService, qualitySvc *QualityProfileService, proposalsSvc *ProposalService) *AcquisitionService {
	return &AcquisitionService{
		repo:      r,
		log:       l,
		search:    NewSearchService(r, source),
		routing:   routingSvc,
		quality:   qualitySvc,
		proposals: proposalsSvc,
		history:   NewSearchHistoryService(r, NewActivityService(r)),
	}
}

// ProcessOutcome is the terminal disposition of one ProcessWant tick, replacing
// the old grabbed bool so the worker can distinguish a parked proposal (which the
// ProposalService already emitted and must NOT be un-parked by a recheck) from a
// real grab and from a genuine no-release reschedule.
type ProcessOutcome int

const (
	// OutcomeNoRelease: no eligible release this tick (no results, all gated out,
	// or a benign grab-CAS dedup no-op). The worker reschedules a recheck.
	OutcomeNoRelease ProcessOutcome = iota
	// OutcomeGrabbed: the want (or its pack siblings) was flipped to 'grabbed' and
	// a download_job created. The worker emits the transition.
	OutcomeGrabbed
	// OutcomeProposed: a propose-segment want's pick was written as a proposal and
	// the want parked at hold='proposed'. The ProposalService already emitted the
	// events; the worker does nothing — critically, it does NOT recheck, which
	// would return the still-'searching' want to 'pending' and un-park it.
	OutcomeProposed
)

// ProcessWant runs the happy path for one claimed want: search → pick → route →
// enqueue, flipping the want to 'grabbed' in a single transaction. It returns
// OutcomeGrabbed with the grabbed want so the worker can emit the transition
// without re-reading, OutcomeNoRelease (nil error) when the search yields no
// eligible release so the worker can reschedule, or OutcomeProposed when the
// want's segment autonomy is 'propose' — the pick was parked as a proposal
// instead of grabbed, and the worker must leave it alone (no recheck).
//
// Every search it runs is recorded as a search run (SearchHistoryService):
// inside the grab's transaction on the grab path, in a transaction of its own
// otherwise, including when it returns an error. The exception is a pick that
// fails to load its quality profile: nothing was decided, so there is nothing
// to record beyond the search's indexer outcomes.
func (s *AcquisitionService) ProcessWant(ctx context.Context, want model.Want) (model.Want, ProcessOutcome, error) {
	// Early skip: a sibling want processed earlier this sequential tick may have
	// grabbed a season pack that already covers this want (GrabWantsForPack flips
	// every covered sibling to 'grabbed' and links it to the one pack job). Re-read
	// it; if it's already grabbed and attached to a live job, the pack has it — no
	// redundant search, no second job.
	if skip, cur, serr := s.alreadyCoveredByPack(ctx, want); serr != nil {
		return model.Want{}, OutcomeNoRelease, serr
	} else if skip {
		return cur, OutcomeGrabbed, nil
	}

	mi, err := s.repo.GetMediaItem(ctx, want.MediaItemID)
	if err != nil {
		return model.Want{}, OutcomeNoRelease, err
	}

	// IMDb id is best-effort: capable indexers (e.g. IPTorrents) accept it for
	// ID-precise search, and the gate verifies it. Absent pre-enrichment, in
	// which case the query and gate fall back to title+year.
	imdbID, err := s.repo.GetMediaItemExternalID(ctx, mi.ID, string(metadata.SourceIMDB))
	if err != nil {
		return model.Want{}, OutcomeNoRelease, err
	}

	// A want for an episode resolves to its season/episode coordinates; movie
	// wants leave epCtx nil and follow the original path unchanged.
	epCtx, err := s.resolveEpisodeCtx(ctx, want)
	if err != nil {
		return model.Want{}, OutcomeNoRelease, err
	}

	// An episode want loads its in-flight season siblings up front: a season pack
	// is chosen and grabbed against the set of wants it covers. Movie wants have no
	// siblings and skip this.
	var siblings []seasonSibling
	if epCtx != nil {
		siblings, err = s.loadSeasonSiblings(ctx, want, epCtx)
		if err != nil {
			return model.Want{}, OutcomeNoRelease, err
		}
	}

	// Load the release blocklist for the processed want and its in-flight season
	// siblings in one batch, so pick can drop any candidate a want has already
	// excluded (a download that failed on it, or one a proposal declined). Movie
	// wants have no siblings — the set is just the one want.
	excl, err := s.loadExclusions(ctx, want, siblings)
	if err != nil {
		return model.Want{}, OutcomeNoRelease, err
	}

	// A season pack is a per-season release, but search is per-want. When the want
	// has ≥2 in-flight season siblings, broaden its query to season scope so packs
	// enter the pool; the first sibling processed grabs the pack and the
	// alreadyCoveredByPack early-skip spares the rest a redundant search.
	seasonScoped := len(siblings) >= 2
	wantID := want.ID
	query := s.wantToQuery(mi, epCtx, seasonScoped)
	startedAt := time.Now()
	resp, searchID, err := s.search.Search(ctx, model.SearchSourceAcquisition, &wantID, query)
	run := runInProgress{
		svc: s,
		rec: SearchRunRecord{
			ID:          searchID,
			Want:        want,
			StartedAt:   startedAt,
			Query:       model.SearchRunQuery{Text: query.Query, Type: string(query.MediaType), SeasonScoped: seasonScoped},
			ResultCount: len(resp.Results),
			Indexers:    resp.Outcomes,
		},
		siblings: siblingWantIDs(want, siblings),
	}
	if err != nil {
		return model.Want{}, OutcomeNoRelease, run.finish(ctx, model.SearchOutcomeIndexersUnavailable,
			apperrors.BadGatewayf("indexer search %q: %v", mi.Title, err).Op("AcquisitionService.ProcessWant"))
	}

	outcome, decisions, err := s.pick(ctx, want, mi, imdbID, epCtx, siblings, resp.Results, excl)
	if err != nil {
		return model.Want{}, OutcomeNoRelease, err
	}
	run.decisions = decisions
	if outcome == nil {
		// Every candidate was gated out — behaviorally identical to no results.
		// The worker reschedules with backoff.
		result := model.SearchOutcomeNothingAcceptable
		if len(resp.Results) == 0 {
			result = model.SearchOutcomeNothingFound
		}
		return model.Want{}, OutcomeNoRelease, run.finish(ctx, result, nil)
	}
	cand := outcome.eval.Subject.Release.Candidate

	// Dispatch at grab: every action slot is resolved (rule-set or default). The
	// picked Subject already carries its Media fields from pick.
	actions, _, err := s.routing.Dispatch(ctx, outcome.eval.Subject)
	if err != nil {
		return model.Want{}, OutcomeNoRelease, run.finish(ctx, model.SearchOutcomeGrabFailed, err)
	}
	savePath, err := s.routing.SavePath(ctx, actions)
	if err != nil {
		return model.Want{}, OutcomeNoRelease, run.finish(ctx, model.SearchOutcomeGrabFailed, err)
	}
	job := repo.CreateDownloadJobParams{
		Protocol:       cand.Protocol,
		MediaType:      "movie",
		MediaItemID:    want.MediaItemID,
		IndexerID:      cand.IndexerID,
		Guid:           cand.GUID,
		CandidateTitle: cand.Title,
		CandidateLink:  cand.Link,
		DownloaderID:   *actions.DownloaderID,
		LibraryID:      *actions.LibraryID,
		NameTemplateID: *actions.NameTemplateID,
		SavePath:       savePath,
	}
	// A series want carries season linkage onto the job. A single also carries the
	// episode_id (the import worker's series branch files the one file back to it);
	// a pack leaves episode_id nil and links N wants, fanning out at import time.
	if epCtx != nil {
		job.MediaType = "series"
		job.SeasonID = epCtx.seasonID
		if !outcome.isPack {
			job.EpisodeID = *want.EpisodeID
		}
	}

	// Propose branch: when this want's segment autonomy is 'propose', the pick is
	// parked as a proposal instead of grabbed. The job (fully resolved above) is
	// what the proposal stores, so approve is a pure DB replay. This sits after
	// both the single and pack linkage paths, so it covers either. loaded once,
	// only on the grab path (a no-release tick never reaches here).
	tracking, err := s.repo.GetTracking(ctx, want.TrackingID)
	if err != nil {
		return model.Want{}, OutcomeNoRelease, run.finish(ctx, model.SearchOutcomeGrabFailed, err)
	}
	if tracking.AutonomyFor(model.WantSegment(want.Segment)) == model.AutonomyPropose {
		if err := s.proposals.ProposeOrSupersede(ctx, want, job, outcome.isPack, outcome.coveredWantIDs, outcome.eval.Bin, outcome.eval.Score, cand.Size, cand.Seeders); err != nil {
			return model.Want{}, OutcomeNoRelease, run.finish(ctx, model.SearchOutcomeGrabFailed, err)
		}
		// The pick was found and parked for approval: the search's result is
		// the grab, and the detail says it waits on a person.
		run.rec.OutcomeDetail = proposedDetail
		if err := run.finish(ctx, model.SearchOutcomeGrabbed, nil); err != nil {
			return model.Want{}, OutcomeNoRelease, err
		}
		return want, OutcomeProposed, nil
	}

	if outcome.isPack {
		var claimed []model.Want
		var processed *model.Want
		if err := s.repo.InTx(ctx, func(r *repo.Repository) error {
			var gerr error
			claimed, gerr = grabPack(ctx, r, job, outcome.coveredWantIDs)
			if gerr != nil {
				return gerr
			}
			// Only the processed want's transition is emitted; sibling coverage is
			// picked up when each sibling's tick hits alreadyCoveredByPack.
			for i := range claimed {
				if claimed[i].ID == want.ID {
					processed = &claimed[i]
				}
			}
			return run.recordIn(ctx, r, processed != nil)
		}); err != nil {
			return model.Want{}, OutcomeNoRelease, run.finish(ctx, model.SearchOutcomeGrabFailed, err)
		}
		if processed == nil {
			// The processed want wasn't claimed — a concurrent grab won it. Benign
			// dedup no-op, behaviorally a no-release.
			return model.Want{}, OutcomeNoRelease, nil
		}
		return *processed, OutcomeGrabbed, nil
	}

	var grabbedWant model.Want
	var grabbed bool
	if err := s.repo.InTx(ctx, func(r *repo.Repository) error {
		var gerr error
		grabbedWant, grabbed, gerr = grabSingle(ctx, r, want, job)
		if gerr != nil {
			return gerr
		}
		return run.recordIn(ctx, r, grabbed)
	}); err != nil {
		return model.Want{}, OutcomeNoRelease, run.finish(ctx, model.SearchOutcomeGrabFailed, err)
	}
	if !grabbed {
		// A benign dedup no-op (the CAS matched 0 rows — a concurrent grab won, or
		// the reaper reset and re-claimed). Behaviorally a no-release, exactly as
		// before the outcome enum.
		return model.Want{}, OutcomeNoRelease, nil
	}
	return grabbedWant, OutcomeGrabbed, nil
}

const (
	// proposedDetail is a grabbed run's detail when the pick was parked as a
	// proposal instead of sent.
	proposedDetail = "proposed for approval"
	// supersededDetail is a run's detail when its pick couldn't be grabbed
	// because the want was no longer searching: a concurrent grab won it.
	supersededDetail = "the want was no longer searching"
)

// runInProgress is the search run ProcessWant is building: what it searched,
// what pick decided, and the season siblings the search covered.
type runInProgress struct {
	svc       *AcquisitionService
	rec       SearchRunRecord
	decisions []model.SearchRunRelease
	siblings  []uuid.UUID
}

// recordIn records the run on the grab path, inside the grab's transaction r.
// claimed reports whether the grab claimed the processed want.
func (p *runInProgress) recordIn(ctx context.Context, r *repo.Repository, claimed bool) error {
	p.rec.Outcome = model.SearchOutcomeGrabbed
	if !claimed {
		p.rec.Outcome = model.SearchOutcomeGrabFailed
		p.rec.OutcomeDetail = supersededDetail
	}
	p.rec.FinishedAt = time.Now()
	return p.svc.history.Record(ctx, r, p.rec, p.decisions, p.siblings)
}

// finish records the run with the given outcome in a transaction of its own and
// returns cause. A cause sets a grab_failed run's detail. When recording fails
// and there is no cause, the recording error is returned; when there is a
// cause, it is returned and the recording error is logged.
func (p *runInProgress) finish(ctx context.Context, outcome model.SearchRunOutcome, cause error) error {
	p.rec.Outcome = outcome
	if cause != nil && outcome == model.SearchOutcomeGrabFailed {
		p.rec.OutcomeDetail = indexer.TruncateOutcomeError(cause.Error())
	}
	p.rec.FinishedAt = time.Now()
	if err := p.svc.history.RecordInTx(ctx, p.rec, p.decisions, p.siblings); err != nil {
		if cause == nil {
			return err
		}
		p.svc.log.Error().
			Err(err).
			Str("want_id", p.rec.Want.ID.String()).
			Str("search_id", p.rec.ID.String()).
			Msg("failed to record search run")
	}
	return cause
}

// siblingWantIDs lists the season siblings a search covered, other than the
// processed want.
func siblingWantIDs(want model.Want, siblings []seasonSibling) []uuid.UUID {
	var ids []uuid.UUID
	for _, sib := range siblings {
		if sib.want.ID != want.ID {
			ids = append(ids, sib.want.ID)
		}
	}
	return ids
}

// grabSingle grabs one want and creates the download_job linked to it. CAS first,
// job second: GrabWant flips 'searching → grabbed' only while the worker still
// owns the want, holding the row lock through commit so concurrent grabbers
// serialize. A 0-row CAS (ok=false) means the want was superseded (a concurrent
// grab won) — a benign no-op, and no job is created. grabbed is set only after
// the job insert, so an insert failure fails the whole tx (want stays 'searching').
//
// It runs on the caller's tx-bound repo r — it does NOT open its own transaction,
// so the caller MUST wrap it in InTx. Package-level (not a method) so ProcessWant's
// auto branch and ProposalService.Approve converge on ONE grab path without a
// service cycle: both pass the tx repo they hold.
func grabSingle(ctx context.Context, r *repo.Repository, want model.Want, jobParams repo.CreateDownloadJobParams) (model.Want, bool, error) {
	gw, ok, err := r.GrabWant(ctx, want.ID)
	if err != nil {
		return model.Want{}, false, err
	}
	if !ok {
		return model.Want{}, false, nil
	}
	job, err := r.CreateDownloadJob(ctx, jobParams)
	if err != nil {
		return model.Want{}, false, err
	}
	if err := r.LinkDownloadJobWant(ctx, job.ID, want.ID); err != nil {
		return model.Want{}, false, err
	}
	return gw, true, nil
}

// grabPack grabs a release covering several in-flight wants in one transaction:
// find-or-create the job by (indexer_id, guid) over in-flight jobs (so converging
// sibling grabs reuse one job, made idempotent by the partial UNIQUE(indexer_id,
// guid) key), batch-grab the covered wants (GrabWantsForPack CASes each from
// pending/searching, clearing any hold), and link only the wants the CAS actually
// claimed. Returns the full claimed set — the caller derives what it needs (the
// auto branch finds the processed want; approve emits all). An empty return means
// every covered want was already advanced or terminal (a concurrent grab or a
// stale pack approval). It runs on the caller's tx-bound repo r — it does NOT
// open its own transaction, so the caller MUST wrap it in InTx. Package-level so
// the auto pack path and ProposalService converge on one grab path.
func grabPack(ctx context.Context, r *repo.Repository, jobParams repo.CreateDownloadJobParams, coveredWantIDs []uuid.UUID) ([]model.Want, error) {
	job, found, err := r.FindActiveDownloadJobByGuid(ctx, jobParams.IndexerID, jobParams.Guid)
	if err != nil {
		return nil, err
	}
	if !found {
		job, err = r.CreateDownloadJob(ctx, jobParams)
		if err != nil {
			return nil, err
		}
	}

	claimed, err := r.GrabWantsForPack(ctx, coveredWantIDs)
	if err != nil {
		return nil, err
	}
	for _, cw := range claimed {
		if lerr := r.LinkDownloadJobWant(ctx, job.ID, cw.ID); lerr != nil {
			return nil, lerr
		}
	}
	return claimed, nil
}

// alreadyCoveredByPack reports whether this want was already grabbed by a sibling's
// season-pack grab earlier in the tick: it re-reads the want and confirms it's
// 'grabbed' with a live linked job. Returns the current want row so the caller can
// emit the (already-)grabbed transition without re-reading. Only episode wants can
// be pack-covered; a movie is single-atom (no sibling pack), so its supersession is
// left to the grab CAS — the dedup contract the movie path relies on.
func (s *AcquisitionService) alreadyCoveredByPack(ctx context.Context, want model.Want) (bool, model.Want, error) {
	if want.EpisodeID == nil {
		return false, model.Want{}, nil
	}
	cur, err := s.repo.GetWant(ctx, want.ID)
	if err != nil {
		return false, model.Want{}, err
	}
	if cur.Status != string(model.WantGrabbed) {
		return false, model.Want{}, nil
	}
	jobs, err := s.repo.ListActiveDownloadJobsByWant(ctx, cur.ID)
	if err != nil {
		return false, model.Want{}, err
	}
	return len(jobs) > 0, cur, nil
}

// loadSeasonSiblings resolves the in-flight episode wants of the processed want's
// tracking+season into (want, episode-number) pairs — the candidate set a season
// pack's coverage is computed against and the count behind the season-scoped
// search threshold. The processed want is itself one of them.
//
// A sibling other than the processed want counts only once its episode has aired
// (air date on or before now): work for an unaired episode must not be attempted
// early, so a pack never grabs its want and it never tips the threshold. The test
// is the air date, not the want's next_run_at — an aired episode waiting out a
// retry backoff also has a future next_run_at and a pack should still take it. An
// undated episode stays a sibling: with no air date to wait for, its own want is
// already searched from creation time (SchedulerService.NextSearchAt), so a pack
// taking it attempts nothing early.
func (s *AcquisitionService) loadSeasonSiblings(ctx context.Context, want model.Want, epCtx *episodeCtx) ([]seasonSibling, error) {
	wants, err := s.repo.ListInFlightWantsForTrackingSeason(ctx, want.TrackingID, epCtx.seasonID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := make([]seasonSibling, 0, len(wants))
	for _, w := range wants {
		if w.EpisodeID == nil {
			continue
		}
		ep, err := s.repo.GetEpisode(ctx, *w.EpisodeID)
		if err != nil {
			return nil, err
		}
		if w.ID != want.ID && ep.AirDate != nil && ep.AirDate.After(now) {
			continue
		}
		out = append(out, seasonSibling{want: w, episode: int(ep.EpisodeNumber)})
	}
	return out, nil
}

// episodeCtx carries the coordinates a series want resolves to. It is nil for
// movie wants. season/episode are the numbers that build the search query and
// gate the parsed release; seasonID identifies the season row the download_job
// links to; title/runtime come from the stored episode row — the Phase 3
// structure sync already persisted them, so no per-episode TMDB call is needed
// (unlike the manual path's GetEpisodeDetails) — and feed the Subject's series
// info and the size-band runtime.
type episodeCtx struct {
	seasonID uuid.UUID
	season   int
	episode  int
	title    *string
	runtime  *int
}

// resolveEpisodeCtx loads the season/episode coordinates for an episode want,
// returning nil for movie wants (EpisodeID unset). Repo errors pass through.
func (s *AcquisitionService) resolveEpisodeCtx(ctx context.Context, want model.Want) (*episodeCtx, error) {
	if want.EpisodeID == nil {
		return nil, nil
	}
	ep, err := s.repo.GetEpisode(ctx, *want.EpisodeID)
	if err != nil {
		return nil, err
	}
	season, err := s.repo.GetSeason(ctx, ep.SeasonID)
	if err != nil {
		return nil, err
	}
	var runtime *int
	if ep.Runtime != nil {
		rt := int(*ep.Runtime)
		runtime = &rt
	}
	return &episodeCtx{
		seasonID: season.ID,
		season:   int(season.SeasonNumber),
		episode:  int(ep.EpisodeNumber),
		title:    ep.Title,
		runtime:  runtime,
	}, nil
}

// wantToQuery builds the indexer query from the stored media_item (no TMDB
// call — title+year are already persisted). The search is free-text across all
// indexers; identity precision comes from the relevance gate matching on the
// ids Prowlarr echoes per result, not from embedding ID tokens (which would
// drop text-only indexers — see the prowlarr adapter).
//
// An episode want queries "<title> S%02dE%02d" by default. When seasonScoped,
// it drops the episode token and queries "<title> S%02d" instead: because the
// prowlarr adapter searches by text, a season query is a superset that returns
// both season packs and the season's individual episodes, so a pack can be
// discovered and grabbed while a single episode still resolves from the same
// pool. The Season/Episode fields ride along unused — the adapter drives off the
// query string + type — kept set to mirror the manual path.
func (s *AcquisitionService) wantToQuery(mi model.MediaItem, ep *episodeCtx, seasonScoped bool) indexer.SearchQuery {
	if ep != nil {
		season, episode := ep.season, ep.episode
		q := indexer.SearchQuery{
			MediaType: indexer.MediaTypeSeries,
			Season:    &season,
			Limit:     100,
		}
		if seasonScoped {
			q.Query = fmt.Sprintf("%s S%02d", mi.Title, ep.season)
		} else {
			q.Query = fmt.Sprintf("%s S%02dE%02d", mi.Title, ep.season, ep.episode)
			q.Episode = &episode
		}
		return q
	}

	query := mi.Title
	if mi.Year != nil {
		query = fmt.Sprintf("%s %d", mi.Title, *mi.Year)
	}
	return indexer.SearchQuery{
		Query:     query,
		MediaType: indexer.MediaTypeMovie,
		Limit:     100,
	}
}

// seasonSibling pairs an in-flight episode want with its episode number, the unit
// the coverage computation works over: a pack's covered want set is the subset of
// siblings whose episode the pack carries.
type seasonSibling struct {
	want    model.Want
	episode int
}

// releaseKey identifies a release by the canonical (indexer_id, guid) pair — the
// key a per-want exclusion is stored and looked up under (infohash doesn't exist
// pre-download, so this is the only stable handle).
type releaseKey struct {
	indexerID int64
	guid      string
}

// exclusionIndex is the in-memory form of the wants' release blocklist for one
// ProcessWant tick: releaseKey → the set of want IDs that have excluded it. Built
// once from a single batched load (processed want + season siblings) and consulted
// per candidate in pick.
type exclusionIndex map[releaseKey]map[uuid.UUID]struct{}

// buildExclusionIndex folds loaded exclusion rows into the lookup index.
func buildExclusionIndex(rows []model.WantReleaseExclusion) exclusionIndex {
	idx := make(exclusionIndex)
	for _, row := range rows {
		key := releaseKey{indexerID: row.IndexerID, guid: row.GUID}
		set, ok := idx[key]
		if !ok {
			set = make(map[uuid.UUID]struct{})
			idx[key] = set
		}
		set[row.WantID] = struct{}{}
	}
	return idx
}

// excludes reports whether the given want has excluded the release (indexerID,
// guid). A nil index (no exclusions loaded) reports false for every lookup.
func (x exclusionIndex) excludes(wantID uuid.UUID, indexerID int64, guid string) bool {
	set, ok := x[releaseKey{indexerID: indexerID, guid: guid}]
	if !ok {
		return false
	}
	_, ok = set[wantID]
	return ok
}

// loadExclusions batch-loads the release blocklist for the processed want and its
// in-flight season siblings, returning the built lookup index. One round trip
// covers the whole coverage set, mirroring GrabWantsForPack's id-array pattern.
func (s *AcquisitionService) loadExclusions(ctx context.Context, want model.Want, siblings []seasonSibling) (exclusionIndex, error) {
	ids := []uuid.UUID{want.ID}
	for _, sib := range siblings {
		if sib.want.ID != want.ID {
			ids = append(ids, sib.want.ID)
		}
	}
	rows, err := s.repo.ListWantReleaseExclusionsForWants(ctx, ids)
	if err != nil {
		return nil, err
	}
	return buildExclusionIndex(rows), nil
}

// pickOutcome is the front-half's selection result: the chosen Evaluation plus
// whether it's a pack and which in-flight wants its grab claims (just the processed
// want for a single; the covered siblings for a pack).
type pickOutcome struct {
	eval           *qualityprofile.Evaluation
	isPack         bool
	coveredWantIDs []uuid.UUID
}

// pick runs the real selection. It builds one Subject per relevance-passing search
// result, partitions them into singles and packs, lets the want's quality profile
// gate → score → rank → pick a winner in each group, then resolves the two with a
// coverage-first policy (choosePick). Returns nil when every candidate was gated
// out. The picked Subject carries its Media fields, so the caller can route it.
//
// Alongside the pick it returns one decision per result: what the checks saw
// in it, its verdict, and the stage and reason that decided it.
func (s *AcquisitionService) pick(ctx context.Context, want model.Want, mi model.MediaItem, imdbID *string, ep *episodeCtx, siblings []seasonSibling, results []indexer.SearchResult, excl exclusionIndex) (*pickOutcome, []model.SearchRunRelease, error) {
	year, tmdbID, runtime := mediaFields(mi)
	media := subjectMedia{Type: model.MediaTypeMovie, Title: mi.Title, Year: year, TmdbID: tmdbID, Runtime: runtime}
	domain := parsing.DomainMovie
	if ep != nil {
		domain = parsing.DomainSeries
		seasonEps, err := s.repo.ListEpisodesForSeason(ctx, ep.seasonID)
		if err != nil {
			return nil, nil, err
		}
		media = subjectMedia{
			Type:           model.MediaTypeSeries,
			Title:          mi.Title,
			Year:           year,
			TmdbID:         tmdbID,
			Runtime:        ep.runtime,
			Season:         &ep.season,
			Episode:        &ep.episode,
			EpisodeTitle:   ep.title,
			SeriesRuntime:  runtime,
			SeasonEpisodes: seasonEps,
		}
	}

	var singleSubjects, packSubjects []model.Subject
	var singleParsed, packParsed []parsing.ParsedRelease
	var relevanceRejects []relevanceReject
	for _, res := range results {
		cand := searchResultToCandidate(res)
		parsed := parsing.Parse(cand.Title, domain)

		// Exclusion gate: a release the processed want has blocklisted (its
		// download already failed, today) is dropped before anything else looks
		// at it. This drops the candidate from the pool entirely — the
		// processed-want half of the exclusion asymmetry. A *sibling's* exclusion
		// is not consulted here; it only carves that sibling out of pack coverage
		// (see coveredWantIDs).
		if excl.excludes(want.ID, cand.IndexerID, cand.GUID) {
			relevanceRejects = append(relevanceRejects, relevanceReject{
				cand: cand, parsed: parsed, pack: domain == parsing.DomainSeries && isPack(parsed),
				stage: model.SearchStageExclusion, gate: "exclusion", reason: "release excluded for this want",
			})
			continue
		}

		// Relevance gate: drop releases that aren't the wanted media before
		// quality even looks at them. This is the autonomous flow's only
		// identity check — the download is filed onto the want by linkage with
		// no import-time re-match — so a wrong release that slips through here
		// would be filed as the movie/episode.
		kind, reason := relevanceReason(res, parsed, mi, imdbID, ep)
		if kind == releaseReject {
			relevanceRejects = append(relevanceRejects, relevanceReject{
				cand: cand, parsed: parsed, pack: domain == parsing.DomainSeries && isPack(parsed),
				stage: model.SearchStageRelevance, gate: "relevance", reason: reason,
			})
			continue
		}

		subject := buildSubject(cand, media)
		if kind == releasePack {
			packSubjects = append(packSubjects, subject)
			packParsed = append(packParsed, parsed)
		} else {
			singleSubjects = append(singleSubjects, subject)
			singleParsed = append(singleParsed, parsed)
		}
	}

	bestSingle, singleSel, err := s.pickGroup(ctx, want.QualityProfileID, singleSubjects)
	if err != nil {
		return nil, nil, err
	}
	bestPack, packSel, err := s.pickGroup(ctx, want.QualityProfileID, packSubjects)
	if err != nil {
		return nil, nil, err
	}
	s.logDecisions(want, singleSel, packSel, relevanceRejects)

	var packCovered []uuid.UUID
	if bestPack != nil {
		packCovered = coveredWantIDs(bestPack, siblings, excl)
	}
	chosen := choosePick(want.ID, bestSingle, bestPack, packCovered)

	var picked *qualityprofile.Evaluation
	if chosen != nil {
		picked = chosen.eval
	}
	decisions := make([]model.SearchRunRelease, 0, len(results))
	decisions = appendQualityDecisions(decisions, singleSel, singleParsed, domain, "single", picked)
	decisions = appendQualityDecisions(decisions, packSel, packParsed, domain, "pack", picked)
	for _, rr := range relevanceRejects {
		decisions = append(decisions, rr.decision(domain))
	}
	return chosen, decisions, nil
}

// appendQualityDecisions appends one decision per evaluation of a group.
// parsed is parallel to sel.All (Pick keeps its subjects' order). The release
// picked across both groups is grabbed; every other passing release is a
// runner-up, including the other group's winner.
func appendQualityDecisions(out []model.SearchRunRelease, sel qualityprofile.Selection, parsed []parsing.ParsedRelease, domain parsing.Domain, grouping string, picked *qualityprofile.Evaluation) []model.SearchRunRelease {
	for i := range sel.All {
		e := &sel.All[i]
		d := releaseDecision(e.Subject.Release.Candidate, parsed[i], domain, grouping)
		d.Parsed.Bin = binLabel(e.Bin)
		score := e.Score
		d.Score = &score
		switch {
		case e == picked:
			d.Verdict = model.SearchVerdictGrabbed
		case e.Passed:
			d.Verdict = model.SearchVerdictRunnerUp
		default:
			d.Verdict = model.SearchVerdictRejected
			stage := model.SearchStageQuality
			gate, detail := e.RejectReason.Gate, e.RejectReason.Detail
			d.Stage, d.Gate, d.Detail = &stage, &gate, &detail
		}
		out = append(out, d)
	}
	return out
}

// releaseDecision builds the identity and parsed attributes of one release's
// decision; the caller sets its verdict.
func releaseDecision(cand model.CandidateFields, parsed parsing.ParsedRelease, domain parsing.Domain, grouping string) model.SearchRunRelease {
	return model.SearchRunRelease{
		IndexerID:   cand.IndexerID,
		IndexerName: cand.Indexer,
		GUID:        cand.GUID,
		Title:       cand.Title,
		Size:        cand.Size,
		Protocol:    cand.Protocol,
		Grouping:    grouping,
		Parsed:      parsedAttributes(parsed, domain),
	}
}

// parsedAttributes is what the checks saw in a release title: its quality
// claims, release group, bin and, for a series, the numbering it covers.
func parsedAttributes(p parsing.ParsedRelease, domain parsing.Domain) model.SearchReleaseParsed {
	out := model.SearchReleaseParsed{
		Resolution:   p.Quality.Resolution.Value,
		Source:       p.Quality.Source.Value,
		Codec:        p.Release.Codec.Value,
		ReleaseGroup: p.Release.ReleaseGroup.Value,
		Bin: binLabel(parsing.BinFor(
			parsing.Source(p.Quality.Source.Value),
			parsing.Resolution(p.Quality.Resolution.Value),
			parsing.Modifier(p.Quality.Modifier.Value),
			domain,
		).Key()),
	}
	if domain == parsing.DomainSeries {
		n := p.Identity.Numbering
		if n.Kind == parsing.NumberingSeasonEpisode {
			season := n.Season.Value
			out.Season = &season
		}
		out.Episodes = n.EpisodeNumbers.Value
		out.FullSeason = n.FullSeason.Value
	}
	return out
}

// pickGroup runs the gate→score→pick engine over one group of subjects (singles or
// packs), returning the winner (nil when the group is empty or fully gated out)
// alongside the full Selection for logging.
func (s *AcquisitionService) pickGroup(ctx context.Context, profileID uuid.UUID, subjects []model.Subject) (*qualityprofile.Evaluation, qualityprofile.Selection, error) {
	if len(subjects) == 0 {
		return nil, qualityprofile.Selection{}, nil
	}
	sel, err := s.quality.Pick(ctx, profileID, subjects)
	if err != nil {
		return nil, qualityprofile.Selection{}, err
	}
	return sel.Picked, sel, nil
}

// packRuntimeMinutes sums the runtimes of the episodes a pack covers, so the size
// band scales to the whole file rather than a single episode. Each covered episode
// contributes its own runtime, falling back to the series runtime, then to 45 minutes
// when neither is known. A full-season pack covers every episode of the season; a range
// covers its listed numbers. Returns nil when nothing summable is found (e.g. the season has no
// episode rows yet), leaving the caller on the single-episode runtime.
func packRuntimeMinutes(parsed parsing.ParsedRelease, seasonEps []model.MediaEpisode, seriesRuntime *int) *int {
	base := 45
	if seriesRuntime != nil && *seriesRuntime > 0 {
		base = *seriesRuntime
	}
	epMinutes := func(e model.MediaEpisode) int {
		if e.Runtime != nil && *e.Runtime > 0 {
			return int(*e.Runtime)
		}
		return base
	}
	n := parsed.Identity.Numbering
	total := 0
	for _, e := range seasonEps {
		if n.FullSeason.Value || containsInt(n.EpisodeNumbers.Value, int(e.EpisodeNumber)) {
			total += epMinutes(e)
		}
	}
	if total == 0 {
		return nil
	}
	return &total
}

// coveredWantIDs is the subset of in-flight siblings a pack's grab claims: every
// sibling for a full-season pack, or those whose episode falls in the pack's range.
// The processed want is itself a sibling, so it's included whenever the pack covers
// it. A sibling that has excluded this exact pack release is carved out of the
// coverage — the pack is neither linked to nor CAS-grabs that want. This is the
// sibling half of the exclusion asymmetry: the processed want's own exclusion
// drops the pack candidate entirely (in pick), while a sibling's exclusion only
// shrinks coverage. Known limitation: the best pack per group is chosen before
// this shrink, so a second-best pack no sibling excludes isn't reconsidered —
// consistent with the single-winner-per-group architecture.
func coveredWantIDs(pack *qualityprofile.Evaluation, siblings []seasonSibling, excl exclusionIndex) []uuid.UUID {
	id := pack.Subject.Release.Identity
	cand := pack.Subject.Release.Candidate
	var ids []uuid.UUID
	for _, sib := range siblings {
		if !id.FullSeason.Value && !containsInt(id.EpisodeNumbers.Value, sib.episode) {
			continue
		}
		if excl.excludes(sib.want.ID, cand.IndexerID, cand.GUID) {
			continue
		}
		ids = append(ids, sib.want.ID)
	}
	return ids
}

// choosePick resolves the single and pack winners with the coverage-first, ≥2-guard
// policy: a pack is chosen only when it covers at least two in-flight wants (one
// grab standing in for ≥2 single grabs); otherwise the single wins; a lone-coverage
// pack is the fallback when no single qualifies. Returns nil when neither group
// produced a winner. Pure — exercised directly by the guard unit test.
func choosePick(wantID uuid.UUID, bestSingle, bestPack *qualityprofile.Evaluation, packCovered []uuid.UUID) *pickOutcome {
	if bestPack != nil && len(packCovered) >= 2 {
		return &pickOutcome{eval: bestPack, isPack: true, coveredWantIDs: packCovered}
	}
	if bestSingle != nil {
		return &pickOutcome{eval: bestSingle, isPack: false, coveredWantIDs: []uuid.UUID{wantID}}
	}
	if bestPack != nil {
		return &pickOutcome{eval: bestPack, isPack: true, coveredWantIDs: packCovered}
	}
	return nil
}

// relevanceReject is a release dropped before quality scoring, by the
// exclusion or the relevance check, with the reason.
type relevanceReject struct {
	cand   model.DownloadCandidate
	parsed parsing.ParsedRelease
	pack   bool
	stage  model.SearchReleaseStage
	gate   string
	reason string
}

// decision is the reject as a search run records it.
func (rr relevanceReject) decision(domain parsing.Domain) model.SearchRunRelease {
	grouping := "single"
	if rr.pack {
		grouping = "pack"
	}
	d := model.SearchRunRelease{
		IndexerID:   rr.cand.IndexerID,
		IndexerName: rr.cand.Indexer,
		GUID:        rr.cand.GUID,
		Title:       rr.cand.Title,
		Size:        rr.cand.Size,
		Protocol:    rr.cand.Protocol,
		Grouping:    grouping,
		Parsed:      parsedAttributes(rr.parsed, domain),
		Verdict:     model.SearchVerdictRejected,
	}
	if rr.stage == model.SearchStageExclusion {
		d.Verdict = model.SearchVerdictExcluded
	}
	stage, gate, detail := rr.stage, rr.gate, rr.reason
	d.Stage, d.Gate, d.Detail = &stage, &gate, &detail
	return d
}

// releaseKind classifies a relevance-passing release by how it satisfies an
// episode want: a single covers exactly the wanted episode, a pack (full-season or
// a multi-episode range covering it) covers several in-flight siblings at once.
// releaseReject means the release isn't the want's at all.
type releaseKind int

const (
	releaseReject releaseKind = iota
	releaseSingle
	releasePack
)

// relevanceReason classifies a search result against the want, returning its kind
// and a human reason when rejected. It composes the series/movie identity match
// (always) with the episode classifier (episode wants only): a movie that passes
// identity is always a single; a series result must be the right show and then
// classifies as single/pack/reject by its numbering.
func relevanceReason(res indexer.SearchResult, parsed parsing.ParsedRelease, mi model.MediaItem, imdbID *string, ep *episodeCtx) (kind releaseKind, reason string) {
	if reason, ok := identityReason(res, parsed, mi, imdbID); !ok {
		return releaseReject, reason
	}
	if ep == nil {
		return releaseSingle, ""
	}
	return classifyEpisodeRelease(parsed, ep)
}

// classifyEpisodeRelease decides whether a series release covers the wanted
// episode as a single or as a pack. It accepts full-season packs and
// multi-episode ranges that include the wanted episode (the coverage-first season
// catch-up), and rejects multi-season packs, partial-season packs, non-standard
// numbering (anime absolute / daily), the wrong season, and any single/range that
// doesn't land on the wanted episode. Pure and total — drives the front-half gate
// and is exercised directly by the unit table test.
func classifyEpisodeRelease(parsed parsing.ParsedRelease, ep *episodeCtx) (kind releaseKind, reason string) {
	n := parsed.Identity.Numbering
	if n.Kind != parsing.NumberingSeasonEpisode {
		return releaseReject, fmt.Sprintf("numbering %q is not standard season/episode", n.Kind)
	}
	// A season-extras/subpack release (e.g. "S01 Extras", "S01 SUBPACK") parses as
	// a full season but carries behind-the-scenes/subtitle content, not the
	// episodes — reject before the FullSeason check treats it as a pack.
	if n.IsSeasonExtra.Value {
		return releaseReject, "season extras/subpack, not episode content"
	}
	if n.IsMultiSeason.Value {
		return releaseReject, "multi-season pack"
	}
	if n.IsPartialSeason.Value {
		return releaseReject, "partial-season pack"
	}
	if n.Season.Value != ep.season {
		return releaseReject, fmt.Sprintf("season %d≠%d", n.Season.Value, ep.season)
	}
	eps := n.EpisodeNumbers.Value
	if n.FullSeason.Value {
		return releasePack, ""
	}
	if len(eps) == 1 && eps[0] == ep.episode {
		return releaseSingle, ""
	}
	if len(eps) > 1 && containsInt(eps, ep.episode) {
		return releasePack, ""
	}
	return releaseReject, fmt.Sprintf("release does not cover wanted episode %d", ep.episode)
}

// containsInt reports whether n is in xs.
func containsInt(xs []int, n int) bool {
	for _, x := range xs {
		if x == n {
			return true
		}
	}
	return false
}

// identityReason reports whether a search result refers to the same work as the
// wanted media item, returning a human reason when it does not. It is
// ID-preferred, mirroring Radarr's ParsingService.FindMovie priority: a result
// carrying a stable id is decided by that id alone (never falling through to the
// fuzzier title check); only an id-less result — the text-only-indexer case —
// is judged by parsed title + year.
//
//   - TMDb id present: accept iff it equals the want's tmdb id, else reject.
//   - else IMDb id present and the want has an imdb id: compare numerically
//     (the want id's "tt" prefix stripped), accept on match, reject on mismatch.
//   - else: parsed title (primary or AKA) must match the wanted title and the
//     parsed year must agree — an absent parsed year (0) passes, since many
//     release names omit it (series releases rarely carry a year).
func identityReason(res indexer.SearchResult, parsed parsing.ParsedRelease, mi model.MediaItem, imdbID *string) (reason string, ok bool) {
	// Only decide on tmdb id when the want actually has one to compare against.
	// A want with no tmdb id (wantTmdb would be 0) must fall through to the imdb
	// and title checks, not reject every id-carrying result as "does not match 0".
	if res.TmdbID != 0 && mi.TmdbID != nil {
		if res.TmdbID == *mi.TmdbID {
			return "", true
		}
		return fmt.Sprintf("tmdbId %d does not match %d", res.TmdbID, *mi.TmdbID), false
	}

	if res.ImdbID != 0 && imdbID != nil {
		if want := imdbNumeric(*imdbID); want != 0 {
			if res.ImdbID == want {
				return "", true
			}
			return fmt.Sprintf("imdbId %d does not match %d", res.ImdbID, want), false
		}
	}

	releaseTitles := append([]string{parsed.Identity.Title.Value}, parsed.Identity.AllTitles.Value...)
	titleOK := false
	for _, rt := range releaseTitles {
		if parsing.TitlesMatch(rt, mi.Title) {
			titleOK = true
			break
		}
	}
	if !titleOK {
		return fmt.Sprintf("title %q does not match %q", parsed.Identity.Title.Value, mi.Title), false
	}

	if py := parsed.Identity.Year.Value; py != 0 && mi.Year != nil && py != int(*mi.Year) {
		return fmt.Sprintf("year %d does not match %d", py, *mi.Year), false
	}

	return "", true
}

// imdbNumeric parses the numeric form of an IMDb id ("tt0137523" → 137523) for
// comparison against the integer ids Prowlarr echoes. Returns 0 when the value
// holds no digits, which the caller treats as "no usable id".
func imdbNumeric(id string) int64 {
	n := int64(0)
	for _, c := range id {
		if c >= '0' && c <= '9' {
			n = n*10 + int64(c-'0')
		}
	}
	return n
}

// mediaFields pulls the movie metadata pick feeds into the engine: year and
// tmdbID for the Subject's Media identity, and the runtime (minutes) that scales
// size bands. A nil runtime (not yet enriched) self-skips the size gate.
func mediaFields(mi model.MediaItem) (year int, tmdbID int64, runtime *int) {
	if mi.Year != nil {
		year = int(*mi.Year)
	}
	if mi.TmdbID != nil {
		tmdbID = *mi.TmdbID
	}
	if mi.Runtime != nil {
		rt := int(*mi.Runtime)
		runtime = &rt
	}
	return year, tmdbID, runtime
}

// binLabel renders a BinKey as a readable "source/resolution/modifier" triple for
// logs — BinKey carries no display Name (that lives in the vocabulary), so the
// identity axes are the log-friendly form.
func binLabel(b parsing.BinKey) string {
	return fmt.Sprintf("%s/%s/%s", b.Source, b.Resolution, b.Modifier)
}

// logDecisions logs each group's pick (bin + score) with the considered count,
// including releases dropped before quality saw them. The per-release verdicts
// are recorded as the search run, not logged.
func (s *AcquisitionService) logDecisions(want model.Want, singleSel, packSel qualityprofile.Selection, relevanceRejects []relevanceReject) {
	considered := len(singleSel.All) + len(packSel.All) + len(relevanceRejects)
	s.logGroupPick(want, "single", singleSel.Picked, considered, len(relevanceRejects))
	s.logGroupPick(want, "pack", packSel.Picked, considered, len(relevanceRejects))
}

// logGroupPick logs the winner of one group (single or pack), or nothing when the
// group produced no pick — the chosen-between-groups decision is implicit in the
// grab that follows.
func (s *AcquisitionService) logGroupPick(want model.Want, group string, picked *qualityprofile.Evaluation, considered, relevanceRejected int) {
	if picked == nil {
		return
	}
	s.log.Info().
		Str("want_id", want.ID.String()).
		Str("group", group).
		Int("considered", considered).
		Int("relevance_rejected", relevanceRejected).
		Str("title", picked.Subject.Release.Candidate.Title).
		Str("bin", binLabel(picked.Bin)).
		Int("score", picked.Score).
		Msg("acquisition picked release")
}
