package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/downloader"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/pathmapping"
	"github.com/kyleaupton/arrflix/internal/repo"
)

// PathMappingService resolves downloader-reported paths into Arrflix's frame
// through each downloader's path mappings, and checks that Arrflix can see a
// downloader's downloads. Checking persists nothing.
type PathMappingService struct {
	repo *repo.Repository
	dlm  *downloader.Manager
	fs   pathmapping.FS
}

// NewPathMappingService builds the service. With a nil manager, every check
// reports that downloaders aren't available.
func NewPathMappingService(r *repo.Repository, dlm *downloader.Manager) *PathMappingService {
	return &PathMappingService{repo: r, dlm: dlm, fs: pathmapping.OS()}
}

const (
	// checkTimeout bounds one downloader's part of a check, so an
	// unreachable downloader doesn't hold up the others.
	checkTimeout = 10 * time.Second
	// ownedLookback is how many of Arrflix's recent jobs on a downloader the
	// check considers; ownedChecked is how many of those still in the
	// downloader it looks for.
	ownedLookback = 50
	ownedChecked  = 5
)

// ToCanonical resolves path, as downloaderID reports it, through that
// downloader's mappings.
func (s *PathMappingService) ToCanonical(ctx context.Context, downloaderID uuid.UUID, path string) (pathmapping.Resolution, error) {
	mappings, err := s.repo.ListPathMappings(ctx, downloaderID)
	if err != nil {
		return pathmapping.Resolution{}, err
	}
	return pathmapping.New(mappings).ToCanonical(path)
}

// PathCheckDraft is a downloader as it stands in an edit form, not
// necessarily saved. ID is the saved downloader it edits, uuid.Nil for a new
// one; a blank password on an existing downloader means its stored one.
type PathCheckDraft struct {
	ID         uuid.UUID
	Type       string
	URL        string
	Username   *string
	Password   *string
	ConfigJSON map[string]any
	Mappings   []model.PathMapping
}

// CheckDraft checks whether Arrflix could see the drafted downloader's
// downloads through the drafted mappings. Mappings with a relative path are
// left out, since they can't be saved.
func (s *PathMappingService) CheckDraft(ctx context.Context, draft PathCheckDraft) (model.PathCheck, error) {
	const op = "PathMappingService.CheckDraft"
	if s.dlm == nil {
		return unavailable("downloaders aren't available"), nil
	}
	password := draft.Password
	if draft.ID != uuid.Nil && (password == nil || *password == "") {
		saved, err := s.repo.GetDownloader(ctx, draft.ID)
		if err != nil {
			return model.PathCheck{}, err
		}
		password = saved.Password
	}
	var cfg []byte
	if draft.ConfigJSON != nil {
		var err error
		if cfg, err = json.Marshal(draft.ConfigJSON); err != nil {
			return model.PathCheck{}, apperrors.Validation("invalid configJson",
				apperrors.Field("body.configJson", err.Error())).Op(op)
		}
	}
	client, err := s.dlm.BuildClientFromConfig(ctx, downloader.ConfigRecord{
		ID:       downloader.InstanceID("path-check-" + uuid.NewString()),
		Type:     downloader.Type(draft.Type),
		URL:      draft.URL,
		Username: draft.Username,
		Password: password,
		Config:   cfg,
	})
	if err != nil {
		return unavailable("Arrflix couldn't connect to the downloader"), nil
	}
	mappings := make([]model.PathMapping, 0, len(draft.Mappings))
	for _, m := range draft.Mappings {
		if filepath.IsAbs(m.DownloaderPath) && filepath.IsAbs(m.ArrflixPath) {
			mappings = append(mappings, cleanMapping(m))
		}
	}
	return s.check(ctx, draft.ID, client, mappings)
}

// Checks checks every saved downloader through its stored mappings.
func (s *PathMappingService) Checks(ctx context.Context) ([]model.DownloaderPathCheck, error) {
	downloaders, err := s.repo.ListDownloaders(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]model.DownloaderPathCheck, len(downloaders))
	errs := make([]error, len(downloaders))
	var wg sync.WaitGroup
	for i, dl := range downloaders {
		wg.Go(func() {
			out[i].DownloaderID = dl.ID
			out[i].Check, errs[i] = s.checkSaved(ctx, dl)
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *PathMappingService) checkSaved(ctx context.Context, dl model.Downloader) (model.PathCheck, error) {
	switch {
	case !dl.Enabled:
		return unavailable("the downloader is disabled"), nil
	case s.dlm == nil:
		return unavailable("downloaders aren't available"), nil
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	client, err := s.dlm.GetClientByID(ctx, dl.ID.String())
	if err != nil {
		return unreachable(err, "Arrflix couldn't connect to the downloader"), nil
	}
	return s.check(ctx, dl.ID, client, dl.PathMappings)
}

// check gathers what the downloader reports and hands it to the pure check.
// downloaderID picks out the downloads Arrflix sent; uuid.Nil means none are
// known.
func (s *PathMappingService) check(ctx context.Context, downloaderID uuid.UUID, client downloader.Client, mappings []model.PathMapping) (model.PathCheck, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	items, err := client.List(ctx)
	if err != nil && !errors.Is(err, downloader.ErrUnsupported) {
		return unreachable(err, "Arrflix couldn't list the downloader's downloads"), nil
	}
	owned := map[string]bool{}
	if downloaderID != uuid.Nil {
		ids, err := s.repo.ListRecentDownloaderExternalIDs(ctx, downloaderID, ownedLookback)
		if err != nil {
			return model.PathCheck{}, err
		}
		for _, id := range ids {
			owned[id] = true
		}
	}
	libraries, err := s.repo.ListLibraries(ctx)
	if err != nil {
		return model.PathCheck{}, err
	}

	finished := slices.DeleteFunc(slices.Clone(items), func(it downloader.Item) bool { return it.Progress < 1 })
	slices.SortFunc(finished, func(a, b downloader.Item) int { return b.AddedAt.Compare(a.AddedAt) })
	in := pathmapping.CheckInput{
		Mappings:  mappings,
		Libraries: libraries,
		SaveFolder: func() (pathmapping.SaveFolder, bool) {
			path, err := client.DefaultSavePath(ctx)
			if err != nil || path == "" {
				return pathmapping.SaveFolder{}, false
			}
			sf := pathmapping.SaveFolder{Path: path}
			if free, err := client.FreeSpace(ctx); err == nil {
				sf.FreeBytes = &free
			}
			return sf, true
		},
	}
	for _, it := range finished {
		d, ok := downloadOf(it)
		switch {
		case !ok:
		case owned[it.ExternalID]:
			if len(in.Owned) < ownedChecked {
				in.Owned = append(in.Owned, d)
			}
		default:
			in.Others = append(in.Others, d)
		}
	}
	return pathmapping.Check(in, s.fs), nil
}

// downloadOf is where a finished item lives, in the downloader's frame. An
// item with no absolute location can't be looked for.
func downloadOf(it downloader.Item) (pathmapping.Download, bool) {
	path := it.ContentPath
	if path == "" && it.SavePath != "" {
		path = filepath.Join(it.SavePath, it.Name)
	}
	if !filepath.IsAbs(path) {
		return pathmapping.Download{}, false
	}
	return pathmapping.Download{Name: it.Name, Path: path, Size: it.TotalSize}, true
}

func unavailable(message string) model.PathCheck {
	return model.PathCheck{
		Status:    model.PathCheckUnavailable,
		Message:   message,
		Found:     []model.PathCheckDownload{},
		Mappings:  []model.PathCheckMapping{},
		Libraries: []model.PathCheckLibrary{},
	}
}

// unreachable is a check that couldn't talk to the downloader. A failed login
// reports the client's own message for it, the one the connection test shows.
func unreachable(err error, fallback string) model.PathCheck {
	if le, ok := downloader.AsLoginError(err); ok {
		return unavailable(le.Message)
	}
	return unavailable(fallback)
}

func cleanMapping(m model.PathMapping) model.PathMapping {
	return model.PathMapping{DownloaderPath: filepath.Clean(m.DownloaderPath), ArrflixPath: filepath.Clean(m.ArrflixPath)}
}

// validatePathMappings returns the mappings cleaned, or the field problems
// with them. Whether an Arrflix path exists isn't checked here: the path
// check reports it, and a mapping may be saved before its storage is mounted.
func validatePathMappings(mappings []model.PathMapping) ([]model.PathMapping, []apperrors.FieldError) {
	var fields []apperrors.FieldError
	out := make([]model.PathMapping, 0, len(mappings))
	seen := make(map[string]bool, len(mappings))
	for i, m := range mappings {
		loc := fmt.Sprintf("body.pathMappings[%d]", i)
		ok := true
		if !filepath.IsAbs(m.DownloaderPath) {
			fields = append(fields, apperrors.Field(loc+".downloaderPath", "must be an absolute path"))
			ok = false
		}
		if !filepath.IsAbs(m.ArrflixPath) {
			fields = append(fields, apperrors.Field(loc+".arrflixPath", "must be an absolute path"))
			ok = false
		}
		if !ok {
			continue
		}
		c := cleanMapping(m)
		if seen[c.DownloaderPath] {
			fields = append(fields, apperrors.Field(loc+".downloaderPath", "another mapping already has this path"))
			continue
		}
		seen[c.DownloaderPath] = true
		out = append(out, c)
	}
	return out, fields
}
