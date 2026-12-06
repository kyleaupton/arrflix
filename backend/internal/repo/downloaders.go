package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	dbgen "github.com/kyleaupton/arrflix/internal/db/sqlc"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
)

type DownloaderRepo interface {
	ListDownloaders(ctx context.Context) ([]model.Downloader, error)
	GetDownloader(ctx context.Context, id uuid.UUID) (model.Downloader, error)
	GetDefaultDownloader(ctx context.Context, protocol string) (model.Downloader, error)
	CreateDownloader(ctx context.Context, params CreateDownloaderParams) (model.Downloader, error)
	UpdateDownloader(ctx context.Context, params UpdateDownloaderParams) (model.Downloader, error)
	DeleteDownloader(ctx context.Context, id uuid.UUID) error
}

// CreateDownloaderParams is the domain-shaped input for CreateDownloader.
// Mirrors the writeable subset of model.Downloader.
type CreateDownloaderParams struct {
	Name           string
	DownloaderType string
	Protocol       string
	URL            string
	Username       *string
	Password       *string
	ConfigJSON     json.RawMessage
	Enabled        bool
	IsDefault      bool
}

// UpdateDownloaderParams is the domain-shaped input for UpdateDownloader.
// Mirrors the writeable subset of model.Downloader plus the target ID.
type UpdateDownloaderParams struct {
	ID             uuid.UUID
	Name           string
	DownloaderType string
	Protocol       string
	URL            string
	Username       *string
	Password       *string
	ConfigJSON     json.RawMessage
	Enabled        bool
	IsDefault      bool
}

// toModelDownloader translates the persistence-shaped dbgen.Downloader into
// the domain-shaped model.Downloader. ConfigJson (raw []byte) becomes a
// json.RawMessage; an empty/nil column is normalized to "{}" so the wire
// payload matches the prior downloaderToMap output (which always emitted at
// least an empty object).
func toModelDownloader(row dbgen.Downloader) model.Downloader {
	cfg := json.RawMessage(row.ConfigJson)
	if len(cfg) == 0 {
		cfg = json.RawMessage(`{}`)
	}
	return model.Downloader{
		ID:           uuidFromPgtype(row.ID),
		Name:         row.Name,
		Type:         row.Type,
		Protocol:     row.Protocol,
		URL:          row.Url,
		Username:     row.Username,
		Password:     row.Password,
		ConfigJSON:   cfg,
		Enabled:      row.Enabled,
		Default:      row.Default,
		PathMappings: []model.PathMapping{},
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
}

func (r *Repository) ListDownloaders(ctx context.Context) ([]model.Downloader, error) {
	rows, err := r.Q.ListDownloaders(ctx)
	if err != nil {
		return nil, apperrors.FromPg(err, "list downloaders")
	}
	mappings, err := r.pathMappingsByDownloader(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]model.Downloader, 0, len(rows))
	for _, row := range rows {
		dl := toModelDownloader(row)
		if m, ok := mappings[dl.ID]; ok {
			dl.PathMappings = m
		}
		out = append(out, dl)
	}
	return out, nil
}

func (r *Repository) GetDownloader(ctx context.Context, id uuid.UUID) (model.Downloader, error) {
	row, err := r.Q.GetDownloader(ctx, pgtypeFromUUID(id))
	if err != nil {
		return model.Downloader{}, apperrors.FromPg(err, "downloader %s not found", id)
	}
	return r.withPathMappings(ctx, toModelDownloader(row))
}

// GetDownloaderForUpdate returns the downloader with its path mappings and
// locks its row until the surrounding transaction ends.
func (r *Repository) GetDownloaderForUpdate(ctx context.Context, id uuid.UUID) (model.Downloader, error) {
	row, err := r.Q.GetDownloaderForUpdate(ctx, pgtypeFromUUID(id))
	if err != nil {
		return model.Downloader{}, apperrors.FromPg(err, "downloader %s not found", id)
	}
	return r.withPathMappings(ctx, toModelDownloader(row))
}

// GetDefaultDownloaderForUpdate returns the protocol's default downloader, if
// there is one, and locks its row until the surrounding transaction ends.
func (r *Repository) GetDefaultDownloaderForUpdate(ctx context.Context, protocol string) (model.Downloader, bool, error) {
	row, err := r.Q.GetDefaultDownloaderForUpdate(ctx, protocol)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return model.Downloader{}, false, nil
		}
		return model.Downloader{}, false, apperrors.FromPg(err, "get default %s downloader", protocol)
	}
	dl, err := r.withPathMappings(ctx, toModelDownloader(row))
	return dl, err == nil, err
}

func (r *Repository) GetDefaultDownloader(ctx context.Context, protocol string) (model.Downloader, error) {
	row, err := r.Q.GetDefaultDownloader(ctx, protocol)
	if err != nil {
		return model.Downloader{}, apperrors.FromPg(err, "default %s downloader not found", protocol)
	}
	return r.withPathMappings(ctx, toModelDownloader(row))
}

func (r *Repository) CreateDownloader(ctx context.Context, params CreateDownloaderParams) (model.Downloader, error) {
	row, err := r.Q.CreateDownloader(ctx, dbgen.CreateDownloaderParams{
		Name:           params.Name,
		DownloaderType: params.DownloaderType,
		Protocol:       params.Protocol,
		Url:            params.URL,
		Username:       params.Username,
		Password:       params.Password,
		ConfigJson:     []byte(params.ConfigJSON),
		Enabled:        params.Enabled,
		IsDefault:      params.IsDefault,
	})
	if err != nil {
		return model.Downloader{}, apperrors.FromPg(err, "create downloader %q", params.Name)
	}
	return toModelDownloader(row), nil
}

func (r *Repository) UpdateDownloader(ctx context.Context, params UpdateDownloaderParams) (model.Downloader, error) {
	row, err := r.Q.UpdateDownloader(ctx, dbgen.UpdateDownloaderParams{
		ID:             pgtypeFromUUID(params.ID),
		Name:           params.Name,
		DownloaderType: params.DownloaderType,
		Protocol:       params.Protocol,
		Url:            params.URL,
		Username:       params.Username,
		Password:       params.Password,
		ConfigJson:     []byte(params.ConfigJSON),
		Enabled:        params.Enabled,
		IsDefault:      params.IsDefault,
	})
	if err != nil {
		return model.Downloader{}, apperrors.FromPg(err, "update downloader %s", params.ID)
	}
	return r.withPathMappings(ctx, toModelDownloader(row))
}

// withPathMappings attaches the downloader's stored path mappings.
func (r *Repository) withPathMappings(ctx context.Context, dl model.Downloader) (model.Downloader, error) {
	mappings, err := r.ListPathMappings(ctx, dl.ID)
	if err != nil {
		return model.Downloader{}, err
	}
	dl.PathMappings = mappings
	return dl, nil
}

func (r *Repository) DeleteDownloader(ctx context.Context, id uuid.UUID) error {
	return apperrors.FromPg(r.Q.DeleteDownloader(ctx, pgtypeFromUUID(id)), "delete downloader %s", id)
}
