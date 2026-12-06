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

// APITokens is API token management: the caller's own tokens under
// /auth/tokens, and an admin's view of any user's tokens under
// /users/{id}/tokens. Every operation needs a browser session (see the
// authzgate map), so a token can never manage tokens.
type APITokens struct {
	svc *service.Services
}

func NewAPITokens(s *service.Services) *APITokens { return &APITokens{svc: s} }

// ----- List -----

type APITokensListInput struct{}

type APITokensListOutput struct {
	Body []model.APIToken
}

func (h *APITokens) List(ctx context.Context, _ *APITokensListInput) (*APITokensListOutput, error) {
	userID, err := userIDFromCtx(ctx, "APITokensHandler.List")
	if err != nil {
		return nil, err
	}
	tokens, err := h.svc.APITokens.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &APITokensListOutput{Body: tokens}, nil
}

// ----- Create -----

type APITokensCreateInput struct {
	Body struct {
		Name      string               `json:"name" required:"true" minLength:"1" maxLength:"64" doc:"What the token is for, e.g. \"Claude\" or \"Home Assistant\""`
		Preset    model.APITokenPreset `json:"preset" required:"true" enum:"read_only,rules,full" doc:"What the token may do, within what its user may do"`
		ExpiresIn string               `json:"expiresIn,omitempty" enum:"30d,90d,1y,never" default:"never" doc:"How long until the token expires"`
	}
}

type APITokensCreateOutput struct {
	Body model.APITokenCreated
}

func (h *APITokens) Create(ctx context.Context, input *APITokensCreateInput) (*APITokensCreateOutput, error) {
	userID, err := userIDFromCtx(ctx, "APITokensHandler.Create")
	if err != nil {
		return nil, err
	}
	created, err := h.svc.APITokens.Create(ctx, userID, input.Body.Name, input.Body.Preset,
		service.APITokenExpiry(input.Body.ExpiresIn))
	if err != nil {
		return nil, err
	}
	return &APITokensCreateOutput{Body: created}, nil
}

// ----- Rename -----

type APITokensRenameInput struct {
	ID   uuid.UUID `path:"id" format:"uuid" doc:"Token id"`
	Body struct {
		Name string `json:"name" required:"true" minLength:"1" maxLength:"64" doc:"New name"`
	}
}

type APITokensRenameOutput struct {
	Body model.APIToken
}

func (h *APITokens) Rename(ctx context.Context, input *APITokensRenameInput) (*APITokensRenameOutput, error) {
	userID, err := userIDFromCtx(ctx, "APITokensHandler.Rename")
	if err != nil {
		return nil, err
	}
	tok, err := h.svc.APITokens.Rename(ctx, userID, input.ID, input.Body.Name)
	if err != nil {
		return nil, err
	}
	return &APITokensRenameOutput{Body: tok}, nil
}

// ----- Revoke -----

type APITokensRevokeInput struct {
	ID uuid.UUID `path:"id" format:"uuid" doc:"Token id"`
}

type APITokensRevokeOutput struct{}

func (h *APITokens) Revoke(ctx context.Context, input *APITokensRevokeInput) (*APITokensRevokeOutput, error) {
	userID, err := userIDFromCtx(ctx, "APITokensHandler.Revoke")
	if err != nil {
		return nil, err
	}
	if err := h.svc.APITokens.Revoke(ctx, userID, input.ID); err != nil {
		return nil, err
	}
	return &APITokensRevokeOutput{}, nil
}

// ----- Revoke all -----

type APITokensRevokeAllInput struct{}

type APITokensRevokeAllOutput struct{}

func (h *APITokens) RevokeAll(ctx context.Context, _ *APITokensRevokeAllInput) (*APITokensRevokeAllOutput, error) {
	userID, err := userIDFromCtx(ctx, "APITokensHandler.RevokeAll")
	if err != nil {
		return nil, err
	}
	if err := h.svc.APITokens.RevokeAll(ctx, userID); err != nil {
		return nil, err
	}
	return &APITokensRevokeAllOutput{}, nil
}

// ----- List a user's tokens -----

type UsersTokensListInput struct {
	UserID uuid.UUID `path:"id" format:"uuid" doc:"User id"`
}

type UsersTokensListOutput struct {
	Body []model.APIToken
}

func (h *APITokens) ListForUser(ctx context.Context, input *UsersTokensListInput) (*UsersTokensListOutput, error) {
	tokens, err := h.svc.APITokens.List(ctx, input.UserID)
	if err != nil {
		return nil, err
	}
	return &UsersTokensListOutput{Body: tokens}, nil
}

// ----- Revoke a user's token -----

type UsersTokensRevokeInput struct {
	UserID  uuid.UUID `path:"id" format:"uuid" doc:"User id"`
	TokenID uuid.UUID `path:"tokenId" format:"uuid" doc:"Token id"`
}

type UsersTokensRevokeOutput struct{}

func (h *APITokens) RevokeForUser(ctx context.Context, input *UsersTokensRevokeInput) (*UsersTokensRevokeOutput, error) {
	if err := h.svc.APITokens.Revoke(ctx, input.UserID, input.TokenID); err != nil {
		return nil, err
	}
	return &UsersTokensRevokeOutput{}, nil
}

// ----- Revoke all of a user's tokens -----

type UsersTokensRevokeAllInput struct {
	UserID uuid.UUID `path:"id" format:"uuid" doc:"User id"`
}

type UsersTokensRevokeAllOutput struct{}

func (h *APITokens) RevokeAllForUser(ctx context.Context, input *UsersTokensRevokeAllInput) (*UsersTokensRevokeAllOutput, error) {
	if err := h.svc.APITokens.RevokeAll(ctx, input.UserID); err != nil {
		return nil, err
	}
	return &UsersTokensRevokeAllOutput{}, nil
}

// ----- Register -----

func (h *APITokens) RegisterHumachi(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "api-tokens-list",
		Method:      http.MethodGet,
		Path:        "/api/v1/auth/tokens",
		Summary:     "List my API tokens",
		Description: "Returns the caller's API tokens: active ones, plus revoked and expired ones until they are swept. Never includes a token's secret.",
		Tags:        []string{"auth"},
	}, h.List)

	huma.Register(api, huma.Operation{
		OperationID:   "api-tokens-create",
		Method:        http.MethodPost,
		Path:          "/api/v1/auth/tokens",
		Summary:       "Create an API token",
		Description:   "Creates a named token that acts as the caller, limited to its preset. The full token is in this response only. 409 while API access is turned off.",
		Tags:          []string{"auth"},
		DefaultStatus: http.StatusCreated,
		Errors:        errsWrite,
	}, h.Create)

	huma.Register(api, huma.Operation{
		OperationID: "api-tokens-rename",
		Method:      http.MethodPatch,
		Path:        "/api/v1/auth/tokens/{id}",
		Summary:     "Rename an API token",
		Description: "Changes the name of one of the caller's tokens. Only the name can change. 404 if the token isn't the caller's.",
		Tags:        []string{"auth"},
		Errors:      errsUpsert,
	}, h.Rename)

	huma.Register(api, huma.Operation{
		OperationID:   "api-tokens-revoke",
		Method:        http.MethodDelete,
		Path:          "/api/v1/auth/tokens/{id}",
		Summary:       "Revoke an API token",
		Description:   "Revokes one of the caller's tokens; it is refused from the next request. Revoking a token that is already revoked or expired succeeds. 404 if the token isn't the caller's.",
		Tags:          []string{"auth"},
		DefaultStatus: http.StatusNoContent,
		Errors:        errsRead,
	}, h.Revoke)

	huma.Register(api, huma.Operation{
		OperationID:   "api-tokens-revoke-all",
		Method:        http.MethodDelete,
		Path:          "/api/v1/auth/tokens",
		Summary:       "Revoke all my API tokens",
		Tags:          []string{"auth"},
		DefaultStatus: http.StatusNoContent,
	}, h.RevokeAll)

	huma.Register(api, huma.Operation{
		OperationID: "users-tokens-list",
		Method:      http.MethodGet,
		Path:        "/api/v1/users/{id}/tokens",
		Summary:     "List a user's API tokens",
		Tags:        []string{"users"},
		Errors:      errsRead,
	}, h.ListForUser)

	huma.Register(api, huma.Operation{
		OperationID:   "users-tokens-revoke",
		Method:        http.MethodDelete,
		Path:          "/api/v1/users/{id}/tokens/{tokenId}",
		Summary:       "Revoke a user's API token",
		Description:   "404 if the token isn't that user's.",
		Tags:          []string{"users"},
		DefaultStatus: http.StatusNoContent,
		Errors:        errsRead,
	}, h.RevokeForUser)

	huma.Register(api, huma.Operation{
		OperationID:   "users-tokens-revoke-all",
		Method:        http.MethodDelete,
		Path:          "/api/v1/users/{id}/tokens",
		Summary:       "Revoke all of a user's API tokens",
		Tags:          []string{"users"},
		DefaultStatus: http.StatusNoContent,
		Errors:        errsRead,
	}, h.RevokeAllForUser)
}
