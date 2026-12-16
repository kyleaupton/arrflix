package handlers

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/service"
)

type Activity struct{ svc *service.Services }

func NewActivity(s *service.Services) *Activity { return &Activity{svc: s} }

// ----- Undo a batch -----

type ActivityUndoBatchInput struct {
	BatchID uuid.UUID `path:"batchId" format:"uuid" doc:"The batch of configuration changes to undo"`
}

type ActivityUndoBatchOutput struct {
	Body model.UndoResult
}

func (h *Activity) UndoBatch(ctx context.Context, input *ActivityUndoBatchInput) (*ActivityUndoBatchOutput, error) {
	out, err := h.svc.Undo.UndoBatch(ctx, input.BatchID)
	if err != nil {
		return nil, err
	}
	return &ActivityUndoBatchOutput{Body: out}, nil
}

func (h *Activity) RegisterHumachi(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "activity-undo-batch",
		Method:      http.MethodPost,
		Path:        "/api/v1/activity/batches/{batchId}/undo",
		Summary:     "Undo a batch of rule changes",
		Description: "Reverses every change one write made to quality profiles, custom formats, tier bindings, routing rules and name templates, all or none. " +
			"Refused with 409, writing nothing, when anything the batch changed has changed since, when the batch touched other configuration or was written by the system, " +
			"or when what it restores is no longer valid. The undo is a batch of its own: undo it to redo.",
		Tags:   []string{"activity"},
		Errors: errsUpsert,
	}, h.UndoBatch)
}
