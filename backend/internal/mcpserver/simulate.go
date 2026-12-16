package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
	"github.com/kyleaupton/arrflix/internal/qualityprofile"
	"github.com/kyleaupton/arrflix/internal/routing"
	"github.com/kyleaupton/arrflix/internal/rules"
	"github.com/kyleaupton/arrflix/internal/service"
)

const maxSimulatedReleases = 50

const simulateQualityDescription = `Runs releases against a quality profile and says which one would be grabbed, and why each other one lost. Use it to check what a profile really does, or to explain why a release was or wasn't picked. It changes nothing and contacts no indexer.

Only a release's title is required, but the verdict is only as good as the input: anything a check needed and didn't get is listed in missing, and that check was skipped. Give size and seeders when you have them, and the title the releases are for, as a mediaItemId from search_library or as facts. Without a runtime, size limits can't be checked.

Between accepted releases, quality decides first, then the custom format score, then seeders, then size. This judges the releases only. A real search also drops releases of other titles and ones that failed before, and prefers a season pack that covers two or more wanted episodes.

Example: {"profileId": "…", "releases": [{"title": "Dune.2021.1080p.BluRay.x264-GRP", "size": 9000000000, "seeders": 40}], "media": {"mediaItemId": "…"}}`

const simulateRoutingDescription = `Shows which routing rules match a release, and the downloader, library, name template and folder it would get. Use it to check that a rule does what its owner means, or to explain where a download went. It changes nothing.

Only the release's title is required. Anything a rule asked about and didn't get is listed in missing, and that rule didn't match because of it. Give the title the release is for, as a mediaItemId from search_library or as facts, when rules look at the year, season or other title facts.

Example: {"mediaType": "movie", "release": {"title": "Dune.2021.2160p.WEB-DL.x265-GRP"}, "media": {"title": "Dune", "year": 2021}}`

type releaseInput struct {
	Title        string     `json:"title" jsonschema:"Release name"`
	Size         *int64     `json:"size,omitempty" jsonschema:"Bytes"`
	Seeders      *int       `json:"seeders,omitempty"`
	Peers        *int       `json:"peers,omitempty" jsonschema:"Leechers"`
	Protocol     *string    `json:"protocol,omitempty" jsonschema:"torrent or usenet"`
	Indexer      *string    `json:"indexer,omitempty" jsonschema:"Indexer name"`
	IndexerID    *int64     `json:"indexerId,omitempty"`
	Categories   []string   `json:"categories,omitempty" jsonschema:"Indexer categories. Leave out if unknown; [] means none."`
	IndexerFlags []string   `json:"indexerFlags,omitempty"`
	Age          *int64     `json:"age,omitempty" jsonschema:"Seconds since it was published"`
	AgeHours     *float64   `json:"ageHours,omitempty"`
	PublishDate  *time.Time `json:"publishDate,omitempty"`
	Grabs        *int       `json:"grabs,omitempty"`
	Filename     *string    `json:"filename,omitempty"`
	Link         *string    `json:"link,omitempty"`
	GUID         *string    `json:"guid,omitempty"`
}

func (r releaseInput) release() service.SimulatedRelease {
	return service.SimulatedRelease{
		Title: r.Title, Size: r.Size, Seeders: r.Seeders, Peers: r.Peers, Protocol: r.Protocol,
		Indexer: r.Indexer, IndexerID: r.IndexerID, Categories: r.Categories, IndexerFlags: r.IndexerFlags,
		Age: r.Age, AgeHours: r.AgeHours, PublishDate: r.PublishDate, Grabs: r.Grabs,
		Filename: r.Filename, Link: r.Link, GUID: r.GUID,
	}
}

type mediaInput struct {
	MediaItemID  *uuid.UUID `json:"mediaItemId,omitempty" jsonschema:"A title in the library, from search_library. Its facts are looked up, so don't also give them."`
	Season       *int       `json:"season,omitempty" jsonschema:"Season number, for a series"`
	Episode      *int       `json:"episode,omitempty" jsonschema:"Episode number, for a series"`
	Title        *string    `json:"title,omitempty" jsonschema:"Title, when not naming one in the library"`
	Year         *int       `json:"year,omitempty"`
	Runtime      *int       `json:"runtime,omitempty" jsonschema:"Minutes; one episode's, for a series"`
	EpisodeTitle *string    `json:"episodeTitle,omitempty"`
}

type simulateQualityInput struct {
	ProfileID uuid.UUID      `json:"profileId" jsonschema:"Quality profile id, from get_configuration"`
	Releases  []releaseInput `json:"releases" jsonschema:"1 to 50 releases competing for the same title"`
	Media     *mediaInput    `json:"media,omitempty" jsonschema:"The title the releases are for"`
	Detail    bool           `json:"detail,omitempty" jsonschema:"Also return how each custom format's conditions were evaluated"`
}

type simulateRoutingInput struct {
	MediaType model.MediaType `json:"mediaType"`
	Release   releaseInput    `json:"release"`
	Media     *mediaInput     `json:"media,omitempty" jsonschema:"The title the release is for"`
	Detail    bool            `json:"detail,omitempty" jsonschema:"Also return how each rule's conditions were evaluated"`
}

type missingView struct {
	Path  string `json:"path"`
	Label string `json:"label"`
}

type rejectionView struct {
	Check  string `json:"check" jsonschema:"bin (quality not accepted), min_seeders, size_min, size_max, or the name of one of the profile's gates"`
	Detail string `json:"detail"`
}

type formatResultView struct {
	CustomFormat ref        `json:"customFormat"`
	Weight       int        `json:"weight" jsonschema:"Added to the score when matched is true"`
	Matched      rules.Tri  `json:"matched" jsonschema:"true, false, or unknown when a needed input is missing or only known after download"`
	Conditions   *traceView `json:"conditions,omitempty"`
}

type releaseVerdict struct {
	Title       Untrusted          `json:"title" jsonschema:"Release name"`
	Verdict     string             `json:"verdict" jsonschema:"grabbed, runner_up (accepted, but another release is better) or rejected"`
	Quality     binView            `json:"quality" jsonschema:"What the release name was read as"`
	QualityRank *int               `json:"qualityRank" jsonschema:"Place in the profile's accepted qualities, 1 being best; null when not accepted"`
	Score       int                `json:"score" jsonschema:"Sum of the matched custom formats' weights"`
	RejectedBy  *rejectionView     `json:"rejectedBy,omitempty" jsonschema:"The first check that failed, for a rejected release"`
	LostOn      string             `json:"lostOn,omitempty" jsonschema:"What decided against a runner_up: quality, score, or tiebreak (seeders, then size)"`
	Formats     []formatResultView `json:"formats" jsonschema:"The profile's custom formats against this release"`
	Missing     []missingView      `json:"missing" jsonschema:"Inputs that were needed but not given. The verdict ignores them, so it isn't final while this isn't empty."`
}

type qualitySimulation struct {
	Profile  ref              `json:"profile"`
	Releases []releaseVerdict `json:"releases" jsonschema:"In the order given"`
}

type ruleResultView struct {
	Rule       ref        `json:"rule"`
	Outcome    string     `json:"outcome" jsonschema:"applied, not_matched, unknown (a needed input is missing, so it didn't apply) or skipped (disabled, or after the rule that ended evaluation)"`
	Conditions *traceView `json:"conditions,omitempty"`
}

type routingSimulation struct {
	Downloader         *ref             `json:"downloader"`
	Library            *ref             `json:"library"`
	NameTemplate       *ref             `json:"nameTemplate"`
	SaveTo             *string          `json:"saveTo" jsonschema:"Folder a rule set, as Arrflix sees it; null leaves it to the downloader"`
	DownloaderSavePath string           `json:"downloaderSavePath,omitempty" jsonschema:"saveTo as the downloader sees it, when path mappings change it"`
	Defaults           []string         `json:"defaults" jsonschema:"Which of downloader, library and nameTemplate no rule set, so the default was used"`
	Rules              []ruleResultView `json:"rules" jsonschema:"Every routing rule, in evaluation order"`
	Missing            []missingView    `json:"missing" jsonschema:"Inputs that a rule asked about but that weren't given. The result isn't final while this isn't empty."`
}

func (s *server) addSimulationTools() {
	addTool(s, "simulate_quality", "Simulate a quality decision", simulateQualityDescription, s.simulateQuality)
	addTool(s, "simulate_routing", "Simulate a routing decision", simulateRoutingDescription, s.simulateRouting)
}

func (s *server) simulateQuality(ctx context.Context, in simulateQualityInput) (qualitySimulation, error) {
	var none qualitySimulation
	if n := len(in.Releases); n == 0 || n > maxSimulatedReleases {
		return none, apperrors.Validation("invalid simulation",
			apperrors.Field("releases", fmt.Sprintf("give 1 to %d releases", maxSimulatedReleases))).Op("mcpserver.simulateQuality")
	}
	var fields []apperrors.FieldError
	releases := make([]service.SimulatedRelease, len(in.Releases))
	for i, r := range in.Releases {
		if r.Title == "" {
			fields = append(fields, apperrors.Field(fmt.Sprintf("releases[%d].title", i), "required"))
		}
		releases[i] = r.release()
	}
	if len(fields) > 0 {
		return none, apperrors.Validation("invalid simulation", fields...).Op("mcpserver.simulateQuality")
	}
	media, err := s.simulatedMedia(ctx, in.Media)
	if err != nil {
		return none, err
	}
	if _, err := s.services.QualityProfiles.GetProfile(ctx, in.ProfileID); err != nil {
		return none, withHint(err, "get_configuration lists the quality profiles")
	}
	sim, err := s.services.QualityProfiles.Simulate(ctx, in.ProfileID, releases, media)
	if err != nil {
		return none, err
	}

	var winner *qualityprofile.Evaluation
	for i := range sim.Results {
		if sim.Results[i].Evaluation.Disposition == qualityprofile.DispositionGrabbed {
			winner = &sim.Results[i].Evaluation
		}
	}
	out := qualitySimulation{Profile: ref{sim.Profile.ID.String(), sim.Profile.Name}, Releases: make([]releaseVerdict, len(sim.Results))}
	for i, r := range sim.Results {
		out.Releases[i] = viewVerdict(sim.Profile, r, winner, in.Detail)
	}
	return out, nil
}

func viewVerdict(profile qualityprofile.Profile, r service.QualityTestResult, winner *qualityprofile.Evaluation, detail bool) releaseVerdict {
	e := r.Evaluation
	v := releaseVerdict{
		Title:       untrusted(e.Subject.Release.Candidate.Title, maxName),
		Verdict:     string(e.Disposition),
		Quality:     viewBin(e.Bin),
		QualityRank: qualityRank(profile, e.Bin),
		Score:       e.Score,
		Formats:     make([]formatResultView, len(e.Trace)),
		Missing:     viewMissing(r.Missing),
	}
	switch {
	case !e.Passed:
		v.RejectedBy = &rejectionView{Check: e.RejectReason.Gate, Detail: e.RejectReason.Detail}
	case winner == nil || e.Disposition == qualityprofile.DispositionGrabbed:
	case e.Bin != winner.Bin:
		v.LostOn = "quality"
	case e.Score != winner.Score:
		v.LostOn = "score"
	default:
		v.LostOn = "tiebreak"
	}
	// The engine traces formats in the profile's order.
	for i, t := range e.Trace {
		f := profile.Formats[i]
		v.Formats[i] = formatResultView{CustomFormat: ref{f.ID.String(), f.Name}, Weight: f.Weight, Matched: t.Result}
		if detail {
			v.Formats[i].Conditions = viewTrace(t)
		}
	}
	return v
}

func qualityRank(p qualityprofile.Profile, b parsing.BinKey) *int {
	i := slices.Index(p.Bins, b)
	if i < 0 {
		return nil
	}
	i++
	return &i
}

func (s *server) simulateRouting(ctx context.Context, in simulateRoutingInput) (routingSimulation, error) {
	var none routingSimulation
	if in.Release.Title == "" {
		return none, apperrors.Validation("invalid simulation", apperrors.Field("release.title", "required")).Op("mcpserver.simulateRouting")
	}
	media, err := s.simulatedMedia(ctx, in.Media)
	if err != nil {
		return none, err
	}
	sim, err := s.services.Routing.Simulate(ctx, in.MediaType, in.Release.release(), media)
	if err != nil {
		return none, err
	}
	names, err := s.ruleTargets(ctx)
	if err != nil {
		return none, err
	}

	e := sim.Evaluation
	out := routingSimulation{
		Downloader:         refTo(e.Final.DownloaderID, names.downloaders),
		Library:            refTo(e.Final.LibraryID, names.libraries),
		NameTemplate:       refTo(e.Final.NameTemplateID, names.nameTemplates),
		SaveTo:             e.Final.SaveTo,
		DownloaderSavePath: e.DownloaderSavePath,
		Defaults:           []string{},
		Rules:              make([]ruleResultView, len(e.Rules)),
		Missing:            viewMissing(sim.Missing),
	}
	for _, d := range []struct {
		name string
		used bool
	}{{"downloader", e.FellBack.Downloader}, {"library", e.FellBack.Library}, {"nameTemplate", e.FellBack.NameTemplate}} {
		if d.used {
			out.Defaults = append(out.Defaults, d.name)
		}
	}
	for i, r := range e.Rules {
		out.Rules[i] = ruleResultView{Rule: ref{r.ID.String(), r.Name}, Outcome: ruleOutcome(r)}
		if in.Detail && r.Trace != nil {
			out.Rules[i].Conditions = viewTrace(*r.Trace)
		}
	}
	return out, nil
}

func ruleOutcome(r routing.RuleEvaluation) string {
	switch {
	case r.Skipped:
		return "skipped"
	case r.Fired:
		return "applied"
	case r.Result == rules.Unknown:
		return "unknown"
	default:
		return "not_matched"
	}
}

// simulatedMedia looks a library title up first, so that a wrong id is told
// apart from the other things a simulation may not find.
func (s *server) simulatedMedia(ctx context.Context, in *mediaInput) (*service.SimulatedMedia, error) {
	if in == nil {
		return nil, nil
	}
	if in.MediaItemID != nil {
		if _, err := s.libraryTitle(ctx, *in.MediaItemID); err != nil {
			return nil, err
		}
	}
	return &service.SimulatedMedia{
		MediaItemID: in.MediaItemID, Season: in.Season, Episode: in.Episode, Title: in.Title,
		Year: in.Year, Runtime: in.Runtime, EpisodeTitle: in.EpisodeTitle,
	}, nil
}

func viewMissing(missing []model.MissingInput) []missingView {
	out := make([]missingView, len(missing))
	for i, m := range missing {
		out[i] = missingView{Path: m.Path, Label: m.Label}
	}
	return out
}

// traceView is one node of an evaluated condition tree. Its schema is written
// by hand in schemaOptions, because the generator refuses recursive types.
type traceView struct {
	Op       string       `json:"op"`
	Result   rules.Tri    `json:"result"`
	Left     *operandView `json:"left,omitempty"`
	Right    *operandView `json:"right,omitempty"`
	Children []*traceView `json:"children,omitempty"`
}

type operandView struct {
	Field string `json:"field,omitempty"`
	Known bool   `json:"known"`
	Value any    `json:"value"`
}

func viewTrace(t rules.Trace) *traceView {
	v := &traceView{Op: string(t.Op), Result: t.Result, Left: viewOperand(t.Left), Right: viewOperand(t.Right)}
	for _, c := range t.Children {
		v.Children = append(v.Children, viewTrace(c))
	}
	return v
}

func viewOperand(r *rules.Resolved) *operandView {
	if r == nil {
		return nil
	}
	v := &operandView{Field: r.Path, Known: r.Available, Value: r.Value}
	if text, ok := r.Value.(string); ok {
		v.Value = untrusted(text, maxName)
	}
	return v
}
