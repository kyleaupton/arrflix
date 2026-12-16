package mcpserver

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/authz"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/service"
)

const (
	maxSearchPage = 10_000
	maxWants      = 50
	maxDownloads  = 20
)

const searchLibraryDescription = `Finds movies and series Arrflix knows about, by part of their title. Use it to get the mediaItemId that get_title and the simulations take.

A title is here once it has files, or once a request for it was approved, so being listed doesn't mean it is downloaded. Use get_title for that. Results are in title order.

Example: {"query": "dune", "mediaType": "movie"}`

const getTitleDescription = `Returns where a title stands: what the library has, what Arrflix is still trying to get (its wants), and its downloads. Use it to answer "why don't I have this yet?".

A want is one movie or episode Arrflix is after, with its last error and when it will next be tried. Pass a want's id to get_search_history to see what its searches found and why each release was rejected. A series comes back as a summary per season, with its unfinished wants and latest downloads; pass season to get every episode, want and download in it.

Example: {"mediaItemId": "…", "season": 2}`

type searchLibraryInput struct {
	Query     string           `json:"query,omitempty" jsonschema:"Part of the title. Leave out to list everything."`
	MediaType *model.MediaType `json:"mediaType,omitempty"`
	Page      int              `json:"page,omitempty" jsonschema:"Starts at 1"`
	PageSize  int              `json:"pageSize,omitempty" jsonschema:"20 by default, at most 100"`
}

type titleView struct {
	MediaItemID string    `json:"mediaItemId"`
	MediaType   string    `json:"mediaType"`
	Title       Untrusted `json:"title"`
	Year        *int32    `json:"year"`
	TmdbID      *int64    `json:"tmdbId"`
}

type librarySearch struct {
	Titles     []titleView `json:"titles"`
	Total      int64       `json:"total" jsonschema:"Matches on all pages"`
	Page       int         `json:"page"`
	TotalPages int         `json:"totalPages"`
}

type getTitleInput struct {
	MediaItemID uuid.UUID `json:"mediaItemId" jsonschema:"From search_library"`
	Season      *int32    `json:"season,omitempty" jsonschema:"Season number, to get one season of a series in full"`
}

type titleStatusView struct {
	State           string     `json:"state" jsonschema:"not_requested, unreleased, awaiting_approval, denied, searching, needs_pick (someone must choose a release), proposed (a release awaits confirmation), downloading, importing, available, partially_available, unavailable or canceled"`
	Working         bool       `json:"working" jsonschema:"Whether work is in flight. An available title that is working is being upgraded."`
	Files           int        `json:"files"`
	Total           int        `json:"total" jsonschema:"Movies or episodes Arrflix has or is after"`
	Available       int        `json:"available"`
	HomeReleaseDate *time.Time `json:"homeReleaseDate,omitempty" jsonschema:"A movie's first digital or physical release, when known"`
}

type seasonView struct {
	Season int32          `json:"season"`
	States map[string]int `json:"states" jsonschema:"How many episodes are in each state"`
}

type episodeView struct {
	Season  int32      `json:"season"`
	Episode int32      `json:"episode"`
	State   string     `json:"state"`
	AirDate *time.Time `json:"airDate"`
}

type wantView struct {
	ID             string    `json:"id"`
	Season         *int32    `json:"season,omitempty"`
	Episode        *int32    `json:"episode,omitempty"`
	Status         string    `json:"status" jsonschema:"pending, searching, grabbed, downloading, imported, available, failed or canceled"`
	Hold           *string   `json:"hold,omitempty" jsonschema:"Why it isn't searched for automatically: needs_pick or proposed"`
	QualityProfile *ref      `json:"qualityProfile,omitempty" jsonschema:"Absent when the token can't read rules"`
	Attempts       int32     `json:"attempts"`
	NextRunAt      time.Time `json:"nextRunAt" jsonschema:"When a pending want is next searched for"`
	LastError      Untrusted `json:"lastError,omitempty"`
}

type downloadView struct {
	ID         string    `json:"id"`
	Season     *int32    `json:"season,omitempty"`
	Episode    *int32    `json:"episode,omitempty" jsonschema:"Absent for a movie and for a season pack"`
	Release    Untrusted `json:"release" jsonschema:"Release name"`
	Status     string    `json:"status" jsonschema:"created, enqueued, downloading, completed, failed or cancelled"`
	Progress   *float64  `json:"progress"`
	Downloader *ref      `json:"downloader,omitempty" jsonschema:"Absent when the token can't read downloaders"`
	Library    ref       `json:"library"`
	LastError  Untrusted `json:"lastError,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

type titleDetail struct {
	titleView
	Status           *titleStatusView `json:"status,omitempty" jsonschema:"Absent for a title with no TMDB id"`
	Seasons          []seasonView     `json:"seasons,omitempty"`
	Episodes         []episodeView    `json:"episodes,omitempty" jsonschema:"Only when season is given"`
	Wants            []wantView       `json:"wants" jsonschema:"For a series without season given, leaves out available and canceled wants"`
	WantsOmitted     int              `json:"wantsOmitted" jsonschema:"Wants left out of the list"`
	Downloads        []downloadView   `json:"downloads" jsonschema:"Newest first"`
	DownloadsOmitted int              `json:"downloadsOmitted" jsonschema:"Older downloads left out of the list"`
}

func (s *server) addTitleTools() {
	addTool(s, "search_library", "Search the library", searchLibraryDescription, s.searchLibrary)
	addTool(s, "get_title", "Get a title", getTitleDescription, s.getTitle)
}

func (s *server) searchLibrary(ctx context.Context, in searchLibraryInput) (librarySearch, error) {
	if in.Page > maxSearchPage {
		return librarySearch{}, apperrors.Validation("invalid search", apperrors.Field("page", "too large")).Op("mcpserver.searchLibrary")
	}
	params := service.LibraryQueryParams{Page: in.Page, PageSize: in.PageSize, Search: in.Query, SortBy: "title", SortDir: "asc"}
	if in.MediaType != nil {
		params.Type = string(*in.MediaType)
	}
	page, err := s.services.Media.ListLibraryItemsPaginated(ctx, params)
	if err != nil {
		return librarySearch{}, err
	}
	out := librarySearch{
		Titles: make([]titleView, len(page.Data)),
		Total:  page.Pagination.Total, Page: page.Pagination.Page, TotalPages: page.Pagination.TotalPages,
	}
	for i, t := range page.Data {
		out.Titles[i] = titleView{MediaItemID: t.ID, MediaType: t.Type, Title: untrusted(t.Title, maxName), Year: t.Year, TmdbID: t.TmdbID}
	}
	return out, nil
}

func (s *server) libraryTitle(ctx context.Context, id uuid.UUID) (model.MediaItem, error) {
	item, err := s.services.Media.GetLibraryItem(ctx, id)
	return item, withHint(err, "search_library finds a title's mediaItemId")
}

type episodeNumber struct{ season, episode int32 }

func (s *server) getTitle(ctx context.Context, in getTitleInput) (titleDetail, error) {
	const op = "mcpserver.getTitle"
	item, err := s.libraryTitle(ctx, in.MediaItemID)
	if err != nil {
		return titleDetail{}, err
	}
	series := item.Type == string(model.MediaTypeSeries)
	if in.Season != nil && !series {
		return titleDetail{}, apperrors.Validation("invalid title", apperrors.Field("season", "a movie has no season")).Op(op)
	}

	seasonNumbers := map[uuid.UUID]int32{}
	if series {
		seasons, err := s.services.Media.ListSeasons(ctx, item.ID)
		if err != nil {
			return titleDetail{}, err
		}
		found := in.Season == nil
		for _, season := range seasons {
			seasonNumbers[season.ID] = season.SeasonNumber
			found = found || season.SeasonNumber == *in.Season
		}
		if !found {
			return titleDetail{}, apperrors.NotFoundf("the series has no season %d; leave season out to list its seasons", *in.Season).Op(op)
		}
	}

	out := titleDetail{titleView: titleView{
		MediaItemID: item.ID.String(), MediaType: item.Type, Title: untrusted(item.Title, maxName), Year: item.Year, TmdbID: item.TmdbID,
	}}
	episodes := map[uuid.UUID]episodeNumber{}
	if item.TmdbID != nil {
		status, err := s.titleStatus(ctx, item)
		if err != nil {
			return titleDetail{}, err
		}
		out.Status = &titleStatusView{
			State: status.State, Working: status.Active, Files: status.Library.FileCount,
			Total: status.Counts.Total, Available: status.Counts.Available, HomeReleaseDate: status.HomeReleaseDate,
		}
		for _, e := range status.Episodes {
			episodes[e.EpisodeID] = episodeNumber{e.SeasonNumber, e.EpisodeNumber}
		}
		out.Seasons, out.Episodes = viewEpisodes(status.Episodes, in.Season)
	}

	if err := s.addWants(ctx, &out, item, in.Season, episodes); err != nil {
		return titleDetail{}, err
	}
	if err := s.addDownloads(ctx, &out, item, in.Season, episodes, seasonNumbers); err != nil {
		return titleDetail{}, err
	}
	return out, nil
}

// titleStatus is the status as the token's user sees it, which is where their
// own pending or denied request shows.
func (s *server) titleStatus(ctx context.Context, item model.MediaItem) (model.TitleStatus, error) {
	viewer := uuid.Nil
	if p, ok := principal.From(ctx); ok && p.UserID != nil {
		viewer = *p.UserID
	}
	return s.services.TitleStatus.Get(ctx, viewer, model.MediaType(item.Type), *item.TmdbID)
}

// viewEpisodes returns one season's episodes, or a summary of every season
// when none is chosen. A movie has neither.
func viewEpisodes(all []model.TitleEpisodeStatus, season *int32) (seasons []seasonView, episodes []episodeView) {
	for _, e := range all {
		if season != nil {
			if e.SeasonNumber == *season {
				episodes = append(episodes, episodeView{Season: e.SeasonNumber, Episode: e.EpisodeNumber, State: e.State, AirDate: e.AirDate})
			}
			continue
		}
		i := slices.IndexFunc(seasons, func(v seasonView) bool { return v.Season == e.SeasonNumber })
		if i < 0 {
			i = len(seasons)
			seasons = append(seasons, seasonView{Season: e.SeasonNumber, States: map[string]int{}})
		}
		seasons[i].States[e.State]++
	}
	return seasons, episodes
}

func (s *server) addWants(ctx context.Context, out *titleDetail, item model.MediaItem, season *int32, episodes map[uuid.UUID]episodeNumber) error {
	_, wants, err := s.services.Tracking.GetByMediaItem(ctx, item.ID)
	if err != nil {
		return err
	}
	held, err := s.heldKeys(ctx)
	if err != nil {
		return err
	}
	// Wants and downloads name things REST only shows with another key.
	var profiles map[uuid.UUID]string
	if held[authz.AdminRulesRead] {
		list, err := s.services.QualityProfiles.ListProfiles(ctx)
		if err != nil {
			return err
		}
		profiles = namesOf(list, func(p model.QualityProfile) (uuid.UUID, string) { return p.ID, p.Name })
	}

	summary := item.Type == string(model.MediaTypeSeries) && season == nil
	out.Wants = []wantView{}
	for _, w := range wants {
		v := wantView{
			ID: w.ID.String(), Status: w.Status, Hold: w.Hold, Attempts: w.AttemptCount,
			NextRunAt: w.NextRunAt, LastError: untrustedPtr(w.LastError, maxUpstreamMessage),
		}
		if w.EpisodeID != nil {
			if n, ok := episodes[*w.EpisodeID]; ok {
				v.Season, v.Episode = &n.season, &n.episode
			}
		}
		if season != nil && (v.Season == nil || *v.Season != *season) {
			continue
		}
		done := w.Status == string(model.WantAvailable) || w.Status == string(model.WantCanceled)
		if summary && (done || len(out.Wants) == maxWants) {
			out.WantsOmitted++
			continue
		}
		if profiles != nil {
			v.QualityProfile = refTo(&w.QualityProfileID, profiles)
		}
		out.Wants = append(out.Wants, v)
	}
	return nil
}

func (s *server) addDownloads(ctx context.Context, out *titleDetail, item model.MediaItem, season *int32, episodes map[uuid.UUID]episodeNumber, seasons map[uuid.UUID]int32) error {
	jobs, err := s.services.DownloadJobs.ListByMediaItem(ctx, item.ID)
	if err != nil {
		return err
	}
	out.Downloads = []downloadView{}
	if len(jobs) == 0 {
		return nil
	}
	libraries, err := s.services.Libraries.List(ctx)
	if err != nil {
		return err
	}
	libraryNames := namesOf(libraries, func(l model.Library) (uuid.UUID, string) { return l.ID, l.Name })
	held, err := s.heldKeys(ctx)
	if err != nil {
		return err
	}
	var downloaders map[uuid.UUID]string
	if held[authz.AdminDownloadersRead] {
		list, err := s.services.Downloaders.List(ctx)
		if err != nil {
			return err
		}
		downloaders = namesOf(list, func(d model.Downloader) (uuid.UUID, string) { return d.ID, d.Name })
	}

	for _, j := range jobs {
		v := downloadView{
			ID: j.ID.String(), Release: untrusted(j.CandidateTitle, maxName), Status: j.Status, Progress: j.Progress,
			Library:   ref{j.LibraryID.String(), libraryNames[j.LibraryID]},
			LastError: untrustedPtr(j.LastError, maxUpstreamMessage), CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt,
		}
		if n, ok := episodes[j.EpisodeID]; ok {
			v.Season, v.Episode = &n.season, &n.episode
		} else if n, ok := seasons[j.SeasonID]; ok {
			v.Season = &n
		}
		if season != nil && (v.Season == nil || *v.Season != *season) {
			continue
		}
		// One season is returned in full.
		if season == nil && len(out.Downloads) == maxDownloads {
			out.DownloadsOmitted++
			continue
		}
		if downloaders != nil {
			v.Downloader = refTo(&j.DownloaderID, downloaders)
		}
		out.Downloads = append(out.Downloads, v)
	}
	return nil
}
