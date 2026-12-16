package service

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/configmanifest"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/template"
)

// NameTemplatesService manages name templates. Each type always has exactly
// one default template once it has one: routing falls back to it when no rule
// sets a template, so losing it would fail every grab of that type. Making a
// template the default demotes the previous one; unsetting or deleting the
// default is refused.
type NameTemplatesService struct {
	repo     *repo.Repository
	activity *ActivityService
}

func NewNameTemplatesService(r *repo.Repository, act *ActivityService) *NameTemplatesService {
	return &NameTemplatesService{repo: r, activity: act}
}

func (s *NameTemplatesService) List(ctx context.Context) ([]model.NameTemplate, error) {
	return s.repo.ListNameTemplates(ctx)
}

func (s *NameTemplatesService) Get(ctx context.Context, id uuid.UUID) (model.NameTemplate, error) {
	return s.repo.GetNameTemplate(ctx, id)
}

func (s *NameTemplatesService) GetDefault(ctx context.Context, typ string) (model.NameTemplate, error) {
	return s.repo.GetDefaultNameTemplate(ctx, typ)
}

// validateNameTemplateInput collects every field-level problem with the
// supplied payload. Returns nil when valid.
func validateNameTemplateInput(name, typ, fileTemplate string, showTemplate, seasonTemplate, movieDirTemplate *string) *apperrors.Error {
	var fields []apperrors.FieldError
	if name == "" {
		fields = append(fields, apperrors.Field("body.name", "required"))
	}
	if typ != "movie" && typ != "series" {
		fields = append(fields, apperrors.Field("body.type", "must be 'movie' or 'series'"))
	}
	if fileTemplate == "" {
		fields = append(fields, apperrors.Field("body.template", "required"))
	}
	if typ == "movie" && (movieDirTemplate == nil || *movieDirTemplate == "") {
		fields = append(fields, apperrors.Field("body.movieDirTemplate", "required for movie type"))
	}
	for _, t := range []struct {
		field string
		text  *string
	}{
		{"template", &fileTemplate}, {"seriesShowTemplate", showTemplate},
		{"seriesSeasonTemplate", seasonTemplate}, {"movieDirTemplate", movieDirTemplate},
	} {
		if t.text == nil {
			continue
		}
		if err := template.Check(*t.text); err != nil {
			fields = append(fields, apperrors.Field("body."+t.field, err.Error()))
		}
	}
	if len(fields) > 0 {
		return apperrors.Validation("invalid name template", fields...)
	}
	return nil
}

func (s *NameTemplatesService) Create(ctx context.Context, name, typ, template string, showTemplate, seasonTemplate, movieDirTemplate *string, isDefault bool) (model.NameTemplate, error) {
	if err := validateNameTemplateInput(name, typ, template, showTemplate, seasonTemplate, movieDirTemplate); err != nil {
		return model.NameTemplate{}, err.Op("NameTemplatesService.Create")
	}

	var out model.NameTemplate
	err := s.repo.InTx(ctx, func(r *repo.Repository) error {
		var demoted *templateDemotion
		if isDefault {
			d, err := s.demoteDefault(ctx, r, typ, uuid.Nil)
			if err != nil {
				return err
			}
			demoted = d
		}
		created, err := r.CreateNameTemplate(ctx, repo.CreateNameTemplateParams{
			Name:                 name,
			Type:                 typ,
			Template:             template,
			SeriesShowTemplate:   showTemplate,
			SeriesSeasonTemplate: seasonTemplate,
			MovieDirTemplate:     movieDirTemplate,
			IsDefault:            isDefault,
		})
		if err != nil {
			return err
		}
		if out, err = r.GetNameTemplate(ctx, created.ID); err != nil {
			return err
		}
		if err := s.recordChange(ctx, r, out.ID, nil, &out, nil); err != nil {
			return err
		}
		return s.recordDemotion(ctx, r, demoted, out.ID)
	})
	return out, err
}

// Update replaces the template. Making it the default demotes its type's
// current default; unsetting the default, or moving the default to another
// type, is refused, since its type would be left without one.
func (s *NameTemplatesService) Update(ctx context.Context, id uuid.UUID, name, typ, template string, showTemplate, seasonTemplate, movieDirTemplate *string, isDefault bool) (model.NameTemplate, error) {
	const op = "NameTemplatesService.Update"
	if err := validateNameTemplateInput(name, typ, template, showTemplate, seasonTemplate, movieDirTemplate); err != nil {
		return model.NameTemplate{}, err.Op(op)
	}

	var out model.NameTemplate
	err := s.repo.InTx(ctx, func(r *repo.Repository) error {
		before, err := r.GetNameTemplateForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if before.Default {
			var fields []apperrors.FieldError
			if !isDefault {
				fields = append(fields, apperrors.Field("body.default", "make another template the default instead"))
			}
			if typ != before.Type {
				fields = append(fields, apperrors.Field("body.type", "make another template the default instead"))
			}
			if len(fields) > 0 {
				return apperrors.Validation(fmt.Sprintf("%q is the default %s template", before.Name, before.Type), fields...).Op(op)
			}
		}
		var demoted *templateDemotion
		if isDefault {
			d, err := s.demoteDefault(ctx, r, typ, id)
			if err != nil {
				return err
			}
			demoted = d
		}
		if _, err := r.UpdateNameTemplate(ctx, repo.UpdateNameTemplateParams{
			ID:                   id,
			Name:                 name,
			Type:                 typ,
			Template:             template,
			SeriesShowTemplate:   showTemplate,
			SeriesSeasonTemplate: seasonTemplate,
			MovieDirTemplate:     movieDirTemplate,
			IsDefault:            isDefault,
		}); err != nil {
			return err
		}
		if out, err = r.GetNameTemplate(ctx, id); err != nil {
			return err
		}
		if err := s.recordChange(ctx, r, id, &before, &out, nil); err != nil {
			return err
		}
		return s.recordDemotion(ctx, r, demoted, id)
	})
	return out, err
}

// Delete removes the template, clearing it from every routing rule that used
// it; each of those rules records the change. Deleting its type's default is
// refused. Deleting one that doesn't exist succeeds and records nothing.
func (s *NameTemplatesService) Delete(ctx context.Context, id uuid.UUID) error {
	return s.repo.InTx(ctx, func(r *repo.Repository) error {
		before, err := r.GetNameTemplateForUpdate(ctx, id)
		if apperrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if before.Default {
			return apperrors.Conflictf("%q is the default %s template: make another %s template the default first",
				before.Name, before.Type, before.Type).Op("NameTemplatesService.Delete")
		}
		rules, err := r.ListRoutingRulesReferencingForUpdate(ctx, repo.RoutingRuleRefs{NameTemplateID: &id})
		if err != nil {
			return err
		}
		if err := r.DeleteNameTemplate(ctx, id); err != nil {
			return err
		}
		cause := activity.ConfigCause{Kind: activity.SubjectNameTemplate, ID: id.String()}
		if err := recordRuleCascade(ctx, s.activity, r, rules, cause); err != nil {
			return err
		}
		return s.recordChange(ctx, r, id, &before, nil, nil)
	})
}

// templateDemotion is a template that lost its default flag to another one.
type templateDemotion struct {
	before, after model.NameTemplate
}

// demoteDefault clears the default flag of the type's current default
// template, unless that is keep. It runs before the promoting write: the
// partial unique index allows one default per type at any moment.
func (s *NameTemplatesService) demoteDefault(ctx context.Context, r *repo.Repository, typ string, keep uuid.UUID) (*templateDemotion, error) {
	prev, found, err := r.GetDefaultNameTemplateForUpdate(ctx, typ)
	if err != nil || !found || prev.ID == keep {
		return nil, err
	}
	if _, err := r.UpdateNameTemplate(ctx, repo.UpdateNameTemplateParams{
		ID:                   prev.ID,
		Name:                 prev.Name,
		Type:                 prev.Type,
		Template:             prev.Template,
		SeriesShowTemplate:   prev.SeriesShowTemplate,
		SeriesSeasonTemplate: prev.SeriesSeasonTemplate,
		MovieDirTemplate:     prev.MovieDirTemplate,
		IsDefault:            false,
	}); err != nil {
		return nil, err
	}
	after, err := r.GetNameTemplate(ctx, prev.ID)
	if err != nil {
		return nil, err
	}
	return &templateDemotion{before: prev, after: after}, nil
}

// recordDemotion records d, if any, as caused by the write to promoted.
func (s *NameTemplatesService) recordDemotion(ctx context.Context, r *repo.Repository, d *templateDemotion, promoted uuid.UUID) error {
	if d == nil {
		return nil
	}
	cause := &activity.ConfigCause{Kind: activity.SubjectNameTemplate, ID: promoted.String()}
	return s.recordChange(ctx, r, d.before.ID, &d.before, &d.after, cause)
}

// recordChange records a template's change; a nil before is a create and a
// nil after a delete.
func (s *NameTemplatesService) recordChange(ctx context.Context, r *repo.Repository, id uuid.UUID, before, after *model.NameTemplate, cause *activity.ConfigCause) error {
	c := configChange{kind: configmanifest.KindNameTemplate, id: id.String(), cause: cause}
	if before != nil {
		c.before, c.name = configmanifest.SnapshotNameTemplate(*before), before.Name
	}
	if after != nil {
		c.after, c.name = configmanifest.SnapshotNameTemplate(*after), after.Name
	}
	return s.activity.recordConfigChange(ctx, r, c)
}

// Default templates installed on startup. Optional parts (edition, media
// info, release group) carry their leading separator inside the conditional,
// so a missing part leaves no doubled space or empty brackets.
const (
	defaultMovieTemplate    = `{{.Media.CleanTitle}} ({{.Media.Year}}){{if .Identity.Edition}} {edition-{{.Identity.Edition}}}{{end}} [{{.Quality.Full}}]{{if .MediaInfo.AudioCodec}}[{{.MediaInfo.AudioCodec}} {{.MediaInfo.AudioChannels}}]{{end}}{{if .MediaInfo.HDR}}[{{.MediaInfo.HDR}}]{{end}}{{if .MediaInfo.VideoCodec}}[{{.MediaInfo.VideoCodec}}]{{end}}{{if .Encode.ReleaseGroup}}-{{.Encode.ReleaseGroup}}{{end}}`
	defaultMovieDirTemplate = `{{.Media.CleanTitle}} ({{.Media.Year}}) {tmdb-{{.Media.TmdbID}}}`

	defaultSeriesTemplate       = `{{.Media.Title}} - S{{.Media.Season}}E{{.Media.Episode}} - {{clean .Media.EpisodeTitle}} [{{.Quality.Full}}]{{if .MediaInfo.AudioCodec}}[{{.MediaInfo.AudioCodec}} {{.MediaInfo.AudioChannels}}]{{end}}{{if .MediaInfo.HDR}}[{{.MediaInfo.HDR}}]{{end}}{{if .MediaInfo.VideoCodec}}[{{.MediaInfo.VideoCodec}}]{{end}}{{if .Encode.ReleaseGroup}}-{{.Encode.ReleaseGroup}}{{end}}`
	defaultSeriesShowTemplate   = `{{.Media.Title}} ({{.Media.Year}})`
	defaultSeriesSeasonTemplate = `Season {{.Media.Season}}`
)

// SeedDefaults installs a default movie and series template for each type
// that has none, so routing can always resolve a template. A type keeps its
// default once it has one, so in practice this seeds only on a fresh install,
// and never touches a template the user created or edited. Each seed records
// its creation in the same transaction, under the principal startup runs as.
func (s *NameTemplatesService) SeedDefaults(ctx context.Context) error {
	movieDir, showDir, seasonDir := defaultMovieDirTemplate, defaultSeriesShowTemplate, defaultSeriesSeasonTemplate
	seeds := []repo.CreateNameTemplateParams{
		{
			Name:             "Default Movie Template",
			Type:             "movie",
			Template:         defaultMovieTemplate,
			MovieDirTemplate: &movieDir,
			IsDefault:        true,
		},
		{
			Name:                 "Default Series Template",
			Type:                 "series",
			Template:             defaultSeriesTemplate,
			SeriesShowTemplate:   &showDir,
			SeriesSeasonTemplate: &seasonDir,
			IsDefault:            true,
		},
	}

	for _, p := range seeds {
		if _, err := s.repo.GetDefaultNameTemplate(ctx, p.Type); err == nil {
			continue
		} else if !apperrors.IsNotFound(err) {
			return err
		}
		err := s.repo.InTx(ctx, func(r *repo.Repository) error {
			created, err := r.CreateNameTemplate(ctx, p)
			if err != nil {
				return err
			}
			after, err := r.GetNameTemplate(ctx, created.ID)
			if err != nil {
				return err
			}
			return s.recordChange(ctx, r, after.ID, nil, &after, nil)
		})
		// A concurrent seeder or a same-named user template surfaces as a
		// conflict and rolls that seed back; the unique default index keeps
		// the result at most one.
		if err != nil && !apperrors.IsConflict(err) {
			return err
		}
	}
	return nil
}

// --- Undo --------------------------------------------------------------------

// parkForUndo gives up cur's name and default flag through r. Names are unique
// and a type has one default, so templates that traded either within the batch
// couldn't otherwise be restored one at a time. It records nothing:
// restoreTemplate or deleteForUndo follows, and records the template's whole
// change.
func (s *NameTemplatesService) parkForUndo(ctx context.Context, r *repo.Repository, cur model.NameTemplate) error {
	_, err := r.UpdateNameTemplate(ctx, repo.UpdateNameTemplateParams{
		ID:                   cur.ID,
		Name:                 "undo " + cur.ID.String(),
		Type:                 cur.Type,
		Template:             cur.Template,
		SeriesShowTemplate:   cur.SeriesShowTemplate,
		SeriesSeasonTemplate: cur.SeriesSeasonTemplate,
		MovieDirTemplate:     cur.MovieDirTemplate,
		IsDefault:            false,
	})
	return err
}

// restoreTemplate writes target as template id's state through r, recreating
// it under id when cur is nil, and records the change from cur. It runs the
// checks a save runs.
func (s *NameTemplatesService) restoreTemplate(ctx context.Context, r *repo.Repository, id uuid.UUID, cur *model.NameTemplate, target model.NameTemplate) error {
	if err := validateNameTemplateInput(target.Name, target.Type, target.Template, target.SeriesShowTemplate, target.SeriesSeasonTemplate, target.MovieDirTemplate); err != nil {
		return notRestorable(err.Op("NameTemplatesService.restoreTemplate"), "name template", target.Name)
	}
	params := repo.CreateNameTemplateParams{
		Name:                 target.Name,
		Type:                 target.Type,
		Template:             target.Template,
		SeriesShowTemplate:   target.SeriesShowTemplate,
		SeriesSeasonTemplate: target.SeriesSeasonTemplate,
		MovieDirTemplate:     target.MovieDirTemplate,
		IsDefault:            target.Default,
	}
	var err error
	if cur == nil {
		_, err = r.InsertNameTemplateWithID(ctx, repo.InsertNameTemplateWithIDParams{ID: id, CreateNameTemplateParams: params})
	} else {
		_, err = r.UpdateNameTemplate(ctx, repo.UpdateNameTemplateParams{
			ID: id, Name: params.Name, Type: params.Type, Template: params.Template,
			SeriesShowTemplate: params.SeriesShowTemplate, SeriesSeasonTemplate: params.SeriesSeasonTemplate,
			MovieDirTemplate: params.MovieDirTemplate, IsDefault: params.IsDefault,
		})
	}
	if err != nil {
		return err
	}
	after, err := r.GetNameTemplate(ctx, id)
	if err != nil {
		return err
	}
	return s.recordChange(ctx, r, id, cur, &after, nil)
}

// deleteForUndo deletes a template the undone batch created, and records it
// with cur, its state when the undo began, as the before. The caller has
// checked no rule outside the batch uses it.
func (s *NameTemplatesService) deleteForUndo(ctx context.Context, r *repo.Repository, cur model.NameTemplate) error {
	if err := r.DeleteNameTemplate(ctx, cur.ID); err != nil {
		return err
	}
	return s.recordChange(ctx, r, cur.ID, &cur, nil, nil)
}
