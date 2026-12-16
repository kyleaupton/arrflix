package handlers

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/service"
)

// ----- Handler -----

// SearchHistory reads what a want's automatic searches considered and why.
type SearchHistory struct{ svc *service.Services }

func NewSearchHistory(s *service.Services) *SearchHistory { return &SearchHistory{svc: s} }

// ----- Get -----

type SearchHistoryGetInput struct {
	ID     uuid.UUID `path:"id" format:"uuid" doc:"Want ID"`
	Cursor string    `query:"cursor" doc:"nextCursor from the previous page of changes"`
}

type SearchHistoryGetOutput struct {
	Body model.SearchHistory
}

func (h *SearchHistory) Get(ctx context.Context, input *SearchHistoryGetInput) (*SearchHistoryGetOutput, error) {
	history, err := h.svc.SearchHistory.History(ctx, input.ID, input.Cursor)
	if err != nil {
		return nil, err
	}
	return &SearchHistoryGetOutput{Body: history}, nil
}

// ----- GetRun -----

type SearchRunsGetInput struct {
	ID uuid.UUID `path:"id" format:"uuid" doc:"Search run ID"`
}

type SearchRunsGetOutput struct {
	Body model.SearchRunDetail
}

func (h *SearchHistory) GetRun(ctx context.Context, input *SearchRunsGetInput) (*SearchRunsGetOutput, error) {
	run, err := h.svc.SearchHistory.Run(ctx, input.ID)
	if err != nil {
		return nil, err
	}
	return &SearchRunsGetOutput{Body: run}, nil
}

// ----- Register -----

func (h *SearchHistory) RegisterHumachi(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "search-history-get",
		Method:      http.MethodGet,
		Path:        "/api/v1/wants/{id}/search-history",
		Summary:     "Get a want's search history",
		Description: "What the want's automatic searches found: how many searches ran and when, the latest search with how each indexer answered and every release it considered grouped by verdict, and the searches whose result changed, newest first. A search that found exactly what the previous one found reads its releases from that search. Releases retention has deleted are reported as expired.",
		Tags:        []string{"search-history"},
		Errors:      errs(errsRead, errsWrite),
	}, h.Get)
	huma.Register(api, huma.Operation{
		OperationID: "search-runs-get",
		Method:      http.MethodGet,
		Path:        "/api/v1/search-runs/{id}",
		Summary:     "Get one search run",
		Description: "One automatic search in full: its query and outcome, how each indexer answered, and every release it considered with its verdict, the check that decided it, and the reason.",
		Tags:        []string{"search-history"},
		Errors:      errs(errsRead),
	}, h.GetRun)
}
