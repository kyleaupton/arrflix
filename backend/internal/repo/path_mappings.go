package repo

import (
	"context"

	"github.com/google/uuid"
	dbgen "github.com/kyleaupton/arrflix/internal/db/sqlc"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
)

func toModelPathMappings(rows []dbgen.PathMapping) []model.PathMapping {
	out := make([]model.PathMapping, 0, len(rows))
	for _, row := range rows {
		out = append(out, model.PathMapping{DownloaderPath: row.DownloaderPath, ArrflixPath: row.ArrflixPath})
	}
	return out
}

// pathMappingsByDownloader returns every downloader's mappings, keyed by
// downloader.
func (r *Repository) pathMappingsByDownloader(ctx context.Context) (map[uuid.UUID][]model.PathMapping, error) {
	rows, err := r.Q.ListPathMappings(ctx)
	if err != nil {
		return nil, apperrors.FromPg(err, "list path mappings")
	}
	grouped := make(map[uuid.UUID][]dbgen.PathMapping)
	for _, row := range rows {
		id := uuidFromPgtype(row.DownloaderID)
		grouped[id] = append(grouped[id], row)
	}
	out := make(map[uuid.UUID][]model.PathMapping, len(grouped))
	for id, rows := range grouped {
		out[id] = toModelPathMappings(rows)
	}
	return out, nil
}

// ListPathMappings returns one downloader's mappings.
func (r *Repository) ListPathMappings(ctx context.Context, downloaderID uuid.UUID) ([]model.PathMapping, error) {
	rows, err := r.Q.ListPathMappingsForDownloader(ctx, pgtypeFromUUID(downloaderID))
	if err != nil {
		return nil, apperrors.FromPg(err, "list path mappings of downloader %s", downloaderID)
	}
	return toModelPathMappings(rows), nil
}

// ReplacePathMappings replaces a downloader's whole mapping set. Callers that
// also write the downloader run both in one transaction.
func (r *Repository) ReplacePathMappings(ctx context.Context, downloaderID uuid.UUID, mappings []model.PathMapping) error {
	id := pgtypeFromUUID(downloaderID)
	if err := r.Q.DeletePathMappingsForDownloader(ctx, id); err != nil {
		return apperrors.FromPg(err, "replace path mappings of downloader %s", downloaderID)
	}
	for _, m := range mappings {
		if err := r.Q.CreatePathMapping(ctx, dbgen.CreatePathMappingParams{
			DownloaderID:   id,
			DownloaderPath: m.DownloaderPath,
			ArrflixPath:    m.ArrflixPath,
		}); err != nil {
			return apperrors.FromPg(err, "create path mapping %q of downloader %s", m.DownloaderPath, downloaderID)
		}
	}
	return nil
}

// ListRecentDownloaderExternalIDs returns the downloader item IDs of the most
// recent download jobs Arrflix sent to downloaderID, newest first.
func (r *Repository) ListRecentDownloaderExternalIDs(ctx context.Context, downloaderID uuid.UUID, limit int32) ([]string, error) {
	ids, err := r.Q.ListRecentDownloaderExternalIDs(ctx, dbgen.ListRecentDownloaderExternalIDsParams{
		DownloaderID: pgtypeFromUUID(downloaderID),
		MaxRows:      limit,
	})
	if err != nil {
		return nil, apperrors.FromPg(err, "list recent download jobs of downloader %s", downloaderID)
	}
	return ids, nil
}
