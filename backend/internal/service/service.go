package service

import (
	"context"
	"fmt"

	tmdb "github.com/cyruzin/golang-tmdb"

	"github.com/kyleaupton/arrflix/internal/config"
	"github.com/kyleaupton/arrflix/internal/downloader"
	prowlarradapter "github.com/kyleaupton/arrflix/internal/indexer/prowlarr"
	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/matcher"
	"github.com/kyleaupton/arrflix/internal/matcher/resolvers"
	"github.com/kyleaupton/arrflix/internal/metadata"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/sse"
	"github.com/kyleaupton/arrflix/internal/titlenotify"
)

type Services struct {
	Acquisition        *AcquisitionService
	Activity           *ActivityService
	APITokens          *APITokenService
	Auth               *AuthService
	Authz              *AuthzService
	Downloaders        *DownloadersService
	DownloadCandidates *DownloadCandidatesService
	EmailProvider      *EmailProviderService
	DownloadJobs       *DownloadJobsService
	Enrichment         *EnrichmentService
	Invites            *InvitesService
	Feed               *FeedService
	Import             *ImportService
	ImportTasks        *ImportTasksService
	Indexer            *IndexerService
	Libraries          *LibrariesService
	Matcher            *MatcherService
	MatchDecisions     *MatchDecisionsService
	Media              *MediaService
	NameTemplates      *NameTemplatesService
	PathMapping        *PathMappingService
	Notifications      *NotificationService
	Proposals          *ProposalService
	QualityProfiles    *QualityProfileService
	Reconcile          *ReconcileService
	Requests           *RequestService
	Scheduler          *SchedulerService
	Routing            *RoutingService
	Undo               *UndoService
	Retention          *RetentionService
	Scanner            *ScannerService
	SearchHistory      *SearchHistoryService
	Sessions           *SessionService
	TitleStatus        *TitleStatusService
	Tracking           *TrackingService
	Settings           *SettingsService
	Setup              *SetupService
	Tmdb               *TmdbService
	UnmatchedFiles     *UnmatchedFilesService
	Users              *UsersService
	VAPID              *VAPIDService
	Wants              *WantService
	Filesystem         *FilesystemService
	Version            *VersionService
}

func New(ctx context.Context, r *repo.Repository, l *logger.Logger, c *config.Config, broker *sse.Broker, opts ...Option) *Services {
	cfg := &cfg{}
	for _, o := range opts {
		o.apply(cfg)
	}

	activity := NewActivityService(r)
	settings := NewSettingsService(r, activity)

	// Resolve TMDB API key: prefer DB setting, fall back to env var
	tmdbKey := c.TmdbAPIKey
	if raw, err := settings.GetRaw(ctx, "tmdb.api_key"); err == nil {
		if str, ok := raw.(string); ok && str != "" {
			tmdbKey = str
		}
	}

	var tmdb *TmdbService
	if cfg.tmdbClient != nil {
		// Test-only path: inject a pre-built TMDB client (e.g. one configured
		// against a fake httptest server). We deliberately skip the OnChange
		// hook below so a later `Settings.Set("tmdb.api_key", ...)` doesn't
		// clobber the injected client by calling InitClient with a real key.
		tmdb = NewTmdbServiceWithClient(r, l, cfg.tmdbClient)
	} else {
		tmdb = NewTmdbService(r, l, tmdbKey)
		// Register onChange hook so TMDB key changes hot-reload the client.
		settings.OnChange("tmdb.api_key", func(ctx context.Context, val any) error {
			return tmdb.InitClient(val.(string))
		})
	}

	prowlarrURL := fmt.Sprintf("http://localhost:%s", c.ProwlarrPort)
	indexer := NewIndexerService(r, l, prowlarrURL, c.ProwlarrAPIKey)
	indexerSource := prowlarradapter.New(indexer.Client(), l)
	media := NewMediaService(r, l, tmdb, settings)
	routingSvc := NewRoutingService(r, activity)
	quality := NewQualityProfileService(r, activity)
	nameTemplates := NewNameTemplatesService(r, activity)
	authz := NewAuthzService(r)
	notifications := NewNotificationService(r, authz)
	sessions := NewSessionService(r, activity, cfg.jwtSecret, c.AccessTokenTTL, c.SessionTTL)
	users := NewUsersService(r, authz, sessions)
	invites := NewInvitesService(r, notifications, settings, l)
	reconcile := NewReconcileService(r, l)
	scheduler := NewSchedulerService(r, l)
	enrichment := NewEnrichmentService(r, l, tmdb, reconcile)
	downloadJobs := NewDownloadJobsService(r, l, cfg.downloaders)
	wants := NewWantService(r, activity)
	titleStatus := NewTitleStatusService(r, authz)
	// Proposals is constructed before Acquisition, which depends on it for the
	// propose branch. broker is in scope from New's params.
	proposals := NewProposalService(r, quality, broker, cfg.titles, l)

	// Matcher: the v1 resolver catalog (path-embed + name-parse) wires
	// up via DefaultRegistry. ScannerService.MatchBatch is the only
	// caller today; manual re-match flows and drop-in flows (when
	// drop-in detection ships) consume the same surface.
	metadataProvider := metadata.NewTmdbProvider(tmdb)
	matcherSvc := NewMatcherService(
		l,
		r,
		metadataProvider,
		resolvers.DefaultRegistry(metadataProvider),
		matcher.DefaultConfig(),
	)
	// MatchDecisionsService is the user-driven half of the match_decision
	// write surface (re-match / un-match / detach / match-by-ID). It
	// writes through the same repo as MatcherService so the supersede
	// chain stays consistent across auto-match and manual flows.
	matchDecisionsSvc := NewMatchDecisionsService(r, l, tmdb, enrichment, metadataProvider, settings, broker)

	return &Services{
		Activity:           activity,
		Acquisition:        NewAcquisitionService(r, l, indexerSource, routingSvc, quality, proposals),
		SearchHistory:      NewSearchHistoryService(r, activity),
		Retention:          NewRetentionService(r),
		Auth:               NewAuthService(r, l, cfg, settings, invites),
		Authz:              authz,
		Downloaders:        NewDownloadersService(r, activity),
		DownloadCandidates: NewDownloadCandidatesService(r, l, indexerSource, media, routingSvc),
		EmailProvider:      NewEmailProviderService(r, activity),
		DownloadJobs:       downloadJobs,
		Enrichment:         enrichment,
		Invites:            invites,
		Filesystem:         NewFilesystemService(),
		Feed:               NewFeedService(r, l, tmdb),
		Import:             NewImportService(r, l),
		ImportTasks:        NewImportTasksService(r),
		Indexer:            indexer,
		Libraries:          NewLibrariesService(r, l, activity),
		Matcher:            matcherSvc,
		MatchDecisions:     matchDecisionsSvc,
		Media:              media,
		NameTemplates:      nameTemplates,
		PathMapping:        NewPathMappingService(r, cfg.downloaders),
		Notifications:      notifications,
		Proposals:          proposals,
		QualityProfiles:    quality,
		Reconcile:          reconcile,
		Requests:           NewRequestService(r, l, tmdb, quality, enrichment, reconcile, authz, titleStatus, notifications, broker),
		Routing:            routingSvc,
		Undo:               NewUndoService(r, activity, quality, routingSvc, nameTemplates),
		Scanner:            NewScannerService(r, l, tmdb, broker, matcherSvc, enrichment),
		Scheduler:          scheduler,
		Sessions:           sessions,
		APITokens:          NewAPITokenService(r, activity, settings),
		Settings:           settings,
		Setup:              NewSetupService(r, users, settings, tmdb),
		Tmdb:               tmdb,
		TitleStatus:        titleStatus,
		Tracking:           NewTrackingService(r, wants, authz),
		UnmatchedFiles:     NewUnmatchedFilesService(r, l, tmdb),
		Users:              users,
		VAPID:              NewVAPIDService(r, activity),
		Wants:              wants,
		Version:            NewVersionService(r, l),
	}
}

type cfg struct {
	jwtSecret   string
	tmdbClient  *tmdb.Client
	titles      *titlenotify.Notifier
	downloaders *downloader.Manager
}

type Option interface{ apply(*cfg) }

type withJWT string

func (w withJWT) apply(c *cfg) { c.jwtSecret = string(w) }

func WithJWTSecret(secret string) Option { return withJWT(secret) }

type withTitles struct{ n *titlenotify.Notifier }

func (w withTitles) apply(c *cfg) { c.titles = w.n }

// WithTitleNotifier injects the title-status notifier. Services that change
// acquisition state announce it through this so mounted views refetch. Omitting
// it leaves the notifier nil, which is a safe no-op — tests that don't assert on
// realtime need not wire one.
func WithTitleNotifier(n *titlenotify.Notifier) Option { return withTitles{n: n} }

type withDownloaders struct{ m *downloader.Manager }

func (w withDownloaders) apply(c *cfg) { c.downloaders = w.m }

// WithDownloaders injects the downloader manager, which services that act on a
// download already handed to the downloader (cancel's arrflix-canceled tag) reach
// it through. Omitting it leaves those actions database-only.
func WithDownloaders(m *downloader.Manager) Option { return withDownloaders{m: m} }

type withTmdbClient struct{ c *tmdb.Client }

func (w withTmdbClient) apply(c *cfg) { c.tmdbClient = w.c }

// WithTmdbClient injects a pre-built TMDB client into service construction.
// Intended for integration tests that point a real *tmdb.Client at a fake
// httptest server. When set, the OnChange hook for "tmdb.api_key" is NOT
// registered — so a subsequent settings write to that key won't replace the
// injected client with a real one.
func WithTmdbClient(c *tmdb.Client) Option { return withTmdbClient{c: c} }

func coalesce(s *string, def string) string {
	if s == nil {
		return def
	}
	return *s
}
