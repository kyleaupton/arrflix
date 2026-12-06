package service

import (
	"context"
	"fmt"
	"os"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/configmanifest"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/repo"
)

type LibrariesService struct {
	repo     *repo.Repository
	log      *logger.Logger
	activity *ActivityService
}

func NewLibrariesService(r *repo.Repository, l *logger.Logger, act *ActivityService) *LibrariesService {
	return &LibrariesService{repo: r, log: l, activity: act}
}

func (s *LibrariesService) List(ctx context.Context) ([]model.Library, error) {
	return s.repo.ListLibraries(ctx)
}

func (s *LibrariesService) Get(ctx context.Context, id uuid.UUID) (model.Library, error) {
	return s.repo.GetLibrary(ctx, id)
}

func (s *LibrariesService) GetDefault(ctx context.Context, typ string) (model.Library, error) {
	return s.repo.GetDefaultLibrary(ctx, typ)
}

func (s *LibrariesService) Create(ctx context.Context, name, typ, rootPath string, enabled bool, isDefault bool) (model.Library, error) {
	if err := s.validateLibraryInput(name, typ, rootPath); err != nil {
		return model.Library{}, err.Op("LibrariesService.Create")
	}
	var out model.Library
	err := s.repo.InTx(ctx, func(r *repo.Repository) error {
		lib, err := r.CreateLibrary(ctx, repo.CreateLibraryParams{
			Name:      name,
			Type:      typ,
			RootPath:  rootPath,
			Enabled:   enabled,
			IsDefault: isDefault,
		})
		if err != nil {
			return err
		}
		out = lib
		return s.recordChange(ctx, r, lib.ID, nil, &lib)
	})
	return out, err
}

func (s *LibrariesService) Update(ctx context.Context, id uuid.UUID, name, typ, rootPath string, enabled bool, isDefault bool) (model.Library, error) {
	if err := s.validateLibraryInput(name, typ, rootPath); err != nil {
		return model.Library{}, err.Op("LibrariesService.Update")
	}
	var out model.Library
	err := s.repo.InTx(ctx, func(r *repo.Repository) error {
		before, err := r.GetLibraryForUpdate(ctx, id)
		if err != nil {
			return err
		}
		lib, err := r.UpdateLibrary(ctx, repo.UpdateLibraryParams{
			ID:        id,
			Name:      name,
			Type:      typ,
			RootPath:  rootPath,
			Enabled:   enabled,
			IsDefault: isDefault,
		})
		if err != nil {
			return err
		}
		out = lib
		return s.recordChange(ctx, r, id, &before, &lib)
	})
	return out, err
}

// Delete removes the library, clearing it from every routing rule that used
// it; each of those rules records the change. Deleting one that doesn't exist
// succeeds and records nothing.
func (s *LibrariesService) Delete(ctx context.Context, id uuid.UUID) error {
	return s.repo.InTx(ctx, func(r *repo.Repository) error {
		before, err := r.GetLibraryForUpdate(ctx, id)
		if apperrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		rules, err := r.ListRoutingRulesReferencingForUpdate(ctx, repo.RoutingRuleRefs{LibraryID: &id})
		if err != nil {
			return err
		}
		if err := r.DeleteLibrary(ctx, id); err != nil {
			return err
		}
		cause := activity.ConfigCause{Kind: activity.SubjectLibrary, ID: id.String()}
		if err := recordRuleCascade(ctx, s.activity, r, rules, cause); err != nil {
			return err
		}
		return s.recordChange(ctx, r, id, &before, nil)
	})
}

// recordChange records a library's change; a nil before is a create and a nil
// after a delete.
func (s *LibrariesService) recordChange(ctx context.Context, r *repo.Repository, id uuid.UUID, before, after *model.Library) error {
	c := configChange{kind: configmanifest.KindLibrary, id: id.String()}
	if before != nil {
		c.before, c.name = configmanifest.SnapshotLibrary(*before), before.Name
	}
	if after != nil {
		c.after, c.name = configmanifest.SnapshotLibrary(*after), after.Name
	}
	return s.activity.recordConfigChange(ctx, r, c)
}

// validateLibraryInput collects every field-level problem with the supplied
// library payload before returning. Callers see all validation errors at once
// rather than one-at-a-time. Returns nil when the input is valid; otherwise
// returns a *apperrors.Error so the caller can chain .Op() with its own
// method name. The os.Stat failure is logged in full; only the underlying
// error's text is exposed to the caller (path-level errors like "permission
// denied" or "not a directory" are user-safe).
func (s *LibrariesService) validateLibraryInput(name, typ, rootPath string) *apperrors.Error {
	var fields []apperrors.FieldError
	if name == "" {
		fields = append(fields, apperrors.Field("body.name", "required"))
	}
	if typ != "movie" && typ != "series" {
		fields = append(fields, apperrors.Field("body.type", "must be 'movie' or 'series'"))
	}
	if rootPath == "" {
		fields = append(fields, apperrors.Field("body.root_path", "required"))
	} else if _, err := os.Stat(rootPath); err != nil {
		// Log the original error so ops can see syscall-level context.
		// Surface a path-level summary to the caller — path-error text is
		// user-safe ("permission denied", "not a directory", etc.).
		s.log.Warn().
			Err(err).
			Str("root_path", rootPath).
			Msg("library root path not accessible")
		fields = append(fields, apperrors.Field("body.root_path", fmt.Sprintf("not accessible: %v", err)))
	}
	if len(fields) > 0 {
		return apperrors.Validation("invalid library", fields...)
	}
	return nil
}
