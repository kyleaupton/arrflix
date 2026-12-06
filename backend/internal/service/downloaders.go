package service

import (
	"context"
	"encoding/json"
	"net/url"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/configmanifest"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/repo"
)

type DownloadersService struct {
	repo     *repo.Repository
	activity *ActivityService
}

func NewDownloadersService(r *repo.Repository, act *ActivityService) *DownloadersService {
	return &DownloadersService{repo: r, activity: act}
}

func (s *DownloadersService) List(ctx context.Context) ([]model.Downloader, error) {
	return s.repo.ListDownloaders(ctx)
}

func (s *DownloadersService) Get(ctx context.Context, id uuid.UUID) (model.Downloader, error) {
	return s.repo.GetDownloader(ctx, id)
}

func (s *DownloadersService) GetDefault(ctx context.Context, protocol string) (model.Downloader, error) {
	return s.repo.GetDefaultDownloader(ctx, protocol)
}

// validateDownloaderInput collects every field-level problem with the supplied
// downloader payload, its path mappings included, before returning. It returns
// the cleaned mappings, or the error when the input is invalid.
func validateDownloaderInput(name, downloaderType, protocol, downloaderURL string, mappings []model.PathMapping) ([]model.PathMapping, *apperrors.Error) {
	cleaned, fields := validatePathMappings(mappings)
	if name == "" {
		fields = append(fields, apperrors.Field("body.name", "required"))
	}
	if downloaderType != "qbittorrent" {
		fields = append(fields, apperrors.Field("body.type", "must be 'qbittorrent'"))
	}
	if protocol != "torrent" && protocol != "usenet" {
		fields = append(fields, apperrors.Field("body.protocol", "must be 'torrent' or 'usenet'"))
	}
	if downloaderURL == "" {
		fields = append(fields, apperrors.Field("body.url", "required"))
	} else if _, err := url.Parse(downloaderURL); err != nil {
		fields = append(fields, apperrors.Field("body.url", "invalid url format"))
	}
	if len(fields) > 0 {
		return nil, apperrors.Validation("invalid downloader", fields...)
	}
	return cleaned, nil
}

// marshalConfig serializes the loose config map to a json.RawMessage. Returns
// a typed Validation error if marshaling fails.
func marshalConfig(configJSON map[string]any, op string) (json.RawMessage, error) {
	if configJSON == nil {
		return nil, nil
	}
	b, err := json.Marshal(configJSON)
	if err != nil {
		return nil, apperrors.Validation("invalid downloader",
			apperrors.Field("body.config_json", "must be valid JSON"),
		).Op(op)
	}
	return json.RawMessage(b), nil
}

func (s *DownloadersService) Create(ctx context.Context, name, downloaderType, protocol, downloaderURL string, username, password *string, configJSON map[string]any, enabled, isDefault bool, mappings []model.PathMapping) (model.Downloader, error) {
	mappings, verr := validateDownloaderInput(name, downloaderType, protocol, downloaderURL, mappings)
	if verr != nil {
		return model.Downloader{}, verr.Op("DownloadersService.Create")
	}
	cfg, err := marshalConfig(configJSON, "DownloadersService.Create")
	if err != nil {
		return model.Downloader{}, err
	}

	var out model.Downloader
	err = s.repo.InTx(ctx, func(r *repo.Repository) error {
		var demoted *demotion
		if isDefault {
			d, err := s.demoteDefault(ctx, r, protocol, uuid.Nil)
			if err != nil {
				return err
			}
			demoted = d
		}
		dl, err := r.CreateDownloader(ctx, repo.CreateDownloaderParams{
			Name:           name,
			DownloaderType: downloaderType,
			Protocol:       protocol,
			URL:            downloaderURL,
			Username:       username,
			Password:       password,
			ConfigJSON:     cfg,
			Enabled:        enabled,
			IsDefault:      isDefault,
		})
		if err != nil {
			return err
		}
		if err := r.ReplacePathMappings(ctx, dl.ID, mappings); err != nil {
			return err
		}
		if out, err = r.GetDownloader(ctx, dl.ID); err != nil {
			return err
		}
		if err := s.recordChange(ctx, r, out.ID, nil, &out, nil); err != nil {
			return err
		}
		return s.recordDemotion(ctx, r, demoted, out.ID)
	})
	return out, err
}

// Update replaces the downloader's settings and path mappings. A nil password
// keeps the stored one.
func (s *DownloadersService) Update(ctx context.Context, id uuid.UUID, name, downloaderType, protocol, downloaderURL string, username, password *string, configJSON map[string]any, enabled, isDefault bool, mappings []model.PathMapping) (model.Downloader, error) {
	mappings, verr := validateDownloaderInput(name, downloaderType, protocol, downloaderURL, mappings)
	if verr != nil {
		return model.Downloader{}, verr.Op("DownloadersService.Update")
	}
	cfg, err := marshalConfig(configJSON, "DownloadersService.Update")
	if err != nil {
		return model.Downloader{}, err
	}

	var out model.Downloader
	err = s.repo.InTx(ctx, func(r *repo.Repository) error {
		before, err := r.GetDownloaderForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if password == nil {
			password = before.Password
		}
		var demoted *demotion
		if isDefault {
			d, err := s.demoteDefault(ctx, r, protocol, id)
			if err != nil {
				return err
			}
			demoted = d
		}
		if _, err := r.UpdateDownloader(ctx, repo.UpdateDownloaderParams{
			ID:             id,
			Name:           name,
			DownloaderType: downloaderType,
			Protocol:       protocol,
			URL:            downloaderURL,
			Username:       username,
			Password:       password,
			ConfigJSON:     cfg,
			Enabled:        enabled,
			IsDefault:      isDefault,
		}); err != nil {
			return err
		}
		if err := r.ReplacePathMappings(ctx, id, mappings); err != nil {
			return err
		}
		if out, err = r.GetDownloader(ctx, id); err != nil {
			return err
		}
		if err := s.recordChange(ctx, r, id, &before, &out, nil); err != nil {
			return err
		}
		return s.recordDemotion(ctx, r, demoted, id)
	})
	return out, err
}

// Delete removes the downloader, clearing it from every routing rule that used
// it; each of those rules records the change. Deleting one that doesn't exist
// succeeds and records nothing.
func (s *DownloadersService) Delete(ctx context.Context, id uuid.UUID) error {
	return s.repo.InTx(ctx, func(r *repo.Repository) error {
		before, err := r.GetDownloaderForUpdate(ctx, id)
		if apperrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		rules, err := r.ListRoutingRulesReferencingForUpdate(ctx, repo.RoutingRuleRefs{DownloaderID: &id})
		if err != nil {
			return err
		}
		if err := r.DeleteDownloader(ctx, id); err != nil {
			return err
		}
		cause := activity.ConfigCause{Kind: activity.SubjectDownloader, ID: id.String()}
		if err := recordRuleCascade(ctx, s.activity, r, rules, cause); err != nil {
			return err
		}
		return s.recordChange(ctx, r, id, &before, nil, nil)
	})
}

// demotion is a downloader that lost its default flag to another one.
type demotion struct {
	before, after model.Downloader
}

// demoteDefault clears the default flag of the protocol's current default
// downloader, unless that is keep. It runs before the promoting write: the
// partial unique index allows one default per protocol at any moment.
func (s *DownloadersService) demoteDefault(ctx context.Context, r *repo.Repository, protocol string, keep uuid.UUID) (*demotion, error) {
	prev, found, err := r.GetDefaultDownloaderForUpdate(ctx, protocol)
	if err != nil || !found || prev.ID == keep {
		return nil, err
	}
	after, err := r.UpdateDownloader(ctx, repo.UpdateDownloaderParams{
		ID:             prev.ID,
		Name:           prev.Name,
		DownloaderType: prev.Type,
		Protocol:       prev.Protocol,
		URL:            prev.URL,
		Username:       prev.Username,
		Password:       prev.Password,
		ConfigJSON:     prev.ConfigJSON,
		Enabled:        prev.Enabled,
		IsDefault:      false,
	})
	if err != nil {
		return nil, err
	}
	return &demotion{before: prev, after: after}, nil
}

// recordDemotion records d, if any, as caused by the write to promoted.
func (s *DownloadersService) recordDemotion(ctx context.Context, r *repo.Repository, d *demotion, promoted uuid.UUID) error {
	if d == nil {
		return nil
	}
	cause := &activity.ConfigCause{Kind: activity.SubjectDownloader, ID: promoted.String()}
	return s.recordChange(ctx, r, d.before.ID, &d.before, &d.after, cause)
}

// recordChange records a downloader's change; a nil before is a create and a
// nil after a delete.
func (s *DownloadersService) recordChange(ctx context.Context, r *repo.Repository, id uuid.UUID, before, after *model.Downloader, cause *activity.ConfigCause) error {
	c := configChange{kind: configmanifest.KindDownloader, id: id.String(), cause: cause}
	if before != nil {
		c.before, c.name = configmanifest.SnapshotDownloader(*before), before.Name
	}
	if after != nil {
		c.after, c.name = configmanifest.SnapshotDownloader(*after), after.Name
	}
	return s.activity.recordConfigChange(ctx, r, c)
}
