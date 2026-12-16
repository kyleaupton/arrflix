package service

import (
	"context"

	"github.com/google/uuid"

	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/repo"
)

// BatchWrite is what one write did to its batch.
type BatchWrite struct {
	// BatchID is nil when the write changed nothing and joined no batch: there
	// is nothing to add to or undo.
	BatchID *uuid.UUID
	// Events are the configuration changes the write recorded, oldest first.
	Events []model.ActivityEvent
}

// InBatch runs write, one call to a service method that changes configuration,
// and returns its batch and what it recorded. join adds the write to an earlier
// batch, so both are undone as one; nil starts a new batch. write must use the
// context it is given.
//
// Only the credential that started a batch may add to it, and not once it has
// been undone. An undo's own batch takes no additions, so that undoing it is
// exactly a redo.
func (s *ActivityService) InBatch(ctx context.Context, join *uuid.UUID, write func(ctx context.Context) error) (BatchWrite, error) {
	id := uuid.New()
	if join != nil {
		id = *join
	}
	var out BatchWrite
	err := write(repo.WithBatch(ctx, repo.Batch{ID: id, Around: func(ctx context.Context, r *repo.Repository, write func() error) error {
		var earlier int
		if join != nil {
			if err := r.LockBatch(ctx, id); err != nil {
				return err
			}
			events, err := r.ListActivityEventsByBatch(ctx, id)
			if err != nil {
				return err
			}
			if err := checkJoin(ctx, r, id, events); err != nil {
				return err
			}
			earlier = len(events)
		}
		if err := write(); err != nil {
			return err
		}
		events, err := r.ListActivityEventsByBatch(ctx, id)
		if err != nil {
			return err
		}
		out.Events = events[earlier:]
		return nil
	}}))
	if err != nil {
		return BatchWrite{}, err
	}
	if join != nil || len(out.Events) > 0 {
		out.BatchID = &id
	}
	return out, nil
}

func checkJoin(ctx context.Context, r *repo.Repository, id uuid.UUID, events []model.ActivityEvent) error {
	const op = "ActivityService.InBatch"
	if len(events) == 0 {
		return apperrors.Validation("invalid batch",
			apperrors.Field("body.batchId", "no such batch; leave it out to start a new one")).Op(op)
	}
	p, _ := principal.From(ctx)
	first := events[0]
	if p.CredentialID == nil || first.ViaCredentialID == nil || *p.CredentialID != *first.ViaCredentialID || p.Credential != first.ViaCredential {
		return apperrors.Conflictf("batch %s was started by someone else; leave batchId out to start a new one", id).Op(op)
	}
	if first.UndoesBatchID != nil {
		return apperrors.Conflictf("batch %s is an undo, which nothing can be added to; leave batchId out to start a new one", id).Op(op)
	}
	if _, undone, err := r.GetLatestUndoOfBatch(ctx, id); err != nil {
		return err
	} else if undone {
		return apperrors.Conflictf("batch %s has been undone; leave batchId out to start a new one", id).Op(op)
	}
	return nil
}

// ListBatch returns every change of a batch, oldest first.
func (s *ActivityService) ListBatch(ctx context.Context, id uuid.UUID) ([]model.ActivityEvent, error) {
	return s.repo.ListActivityEventsByBatch(ctx, id)
}
