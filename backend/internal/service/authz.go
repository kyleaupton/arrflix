package service

import (
	"context"
	"sync"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/authz"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/repo"
)

// AuthzService answers permission checks for a user, backed by a per-user cache
// of their effective grant set. The cache has no TTL: its lifetime is the
// process, and correctness relies on Bust being called whenever a user's grants
// change (role assignment and per-user request settings). Nothing enforces these checks yet —
// this is the primitive; consumers arrive in a later phase.
//
// When the context's principal is an API token acting as the checked user, every
// check is narrowed to the token's preset (authz.PresetKeys). The user's cached
// set is never narrowed itself: the intersection happens at check time, so a
// change to the user's grants reaches all their tokens at once.
type AuthzService struct {
	repo  *repo.Repository
	mu    sync.RWMutex
	cache map[uuid.UUID]*authz.EffectiveSet
	// presets caches each token's preset by token id. A token's preset never
	// changes, so entries never go stale.
	presets map[uuid.UUID]model.APITokenPreset
}

func NewAuthzService(r *repo.Repository) *AuthzService {
	return &AuthzService{
		repo:    r,
		cache:   make(map[uuid.UUID]*authz.EffectiveSet),
		presets: make(map[uuid.UUID]model.APITokenPreset),
	}
}

// tokenKeys returns the preset key set that narrows checks on userID, or nil
// when ctx's principal is not a token acting as userID. A check about some
// other user (who may be notified, say) is never narrowed by the caller's token.
func (s *AuthzService) tokenKeys(ctx context.Context, userID uuid.UUID) (map[string]bool, error) {
	p, ok := principal.From(ctx)
	if !ok || p.Credential != model.CredentialToken || p.UserID == nil || *p.UserID != userID || p.CredentialID == nil {
		return nil, nil
	}
	tokenID := *p.CredentialID

	s.mu.RLock()
	preset, cached := s.presets[tokenID]
	s.mu.RUnlock()
	if !cached {
		tok, found, err := s.repo.GetAPIToken(ctx, tokenID)
		if err != nil {
			return nil, err
		}
		if !found {
			return map[string]bool{}, nil
		}
		preset = tok.Preset
		s.mu.Lock()
		s.presets[tokenID] = preset
		s.mu.Unlock()
	}
	keys, ok := authz.PresetKeys(preset)
	if !ok {
		// An unknown preset grants nothing.
		return map[string]bool{}, nil
	}
	return keys, nil
}

// effectiveSet returns the user's cached grant set, loading it from the repo on
// a miss. A concurrent miss may load twice; the results are identical, so the
// last write wins harmlessly.
func (s *AuthzService) effectiveSet(ctx context.Context, userID uuid.UUID) (*authz.EffectiveSet, error) {
	s.mu.RLock()
	set, ok := s.cache[userID]
	s.mu.RUnlock()
	if ok {
		return set, nil
	}

	grants, err := s.repo.ListUserGrants(ctx, userID)
	if err != nil {
		return nil, err
	}
	set = authz.NewEffectiveSet(grants)

	s.mu.Lock()
	s.cache[userID] = set
	s.mu.Unlock()
	return set, nil
}

// Can reports whether the user holds key for the given resource (nil resource =
// global check). See authz.Resolve for the deny-wins semantics.
func (s *AuthzService) Can(ctx context.Context, userID uuid.UUID, key string, resource *authz.Resource) (bool, error) {
	set, err := s.effectiveSet(ctx, userID)
	if err != nil {
		return false, err
	}
	narrow, err := s.tokenKeys(ctx, userID)
	if err != nil {
		return false, err
	}
	if narrow != nil && !narrow[key] {
		return false, nil
	}
	return authz.Resolve(set, key, resource), nil
}

// Require is Can as a gate: it returns a Forbidden error when the permission is
// absent. The wire detail is deliberately generic — the checked key goes in the
// op/logs, not on the wire, so the keyspace isn't leaked to clients.
func (s *AuthzService) Require(ctx context.Context, userID uuid.UUID, key string, resource *authz.Resource) error {
	ok, err := s.Can(ctx, userID, key, resource)
	if err != nil {
		return err
	}
	if !ok {
		return apperrors.Forbiddenf("insufficient permissions").Op("AuthzService.Require:" + key)
	}
	return nil
}

// EffectiveKeys returns every catalog key the user holds at global scope
// (nil resource), narrowed to the token's preset when ctx's principal is one of
// the user's tokens. It is the capability list /auth/me hands the frontend so the
// UI can gate controls without a second round-trip. Resource-scoped grants are
// intentionally excluded — scoped checks stay server-side.
func (s *AuthzService) EffectiveKeys(ctx context.Context, userID uuid.UUID) ([]string, error) {
	set, err := s.effectiveSet(ctx, userID)
	if err != nil {
		return nil, err
	}
	narrow, err := s.tokenKeys(ctx, userID)
	if err != nil {
		return nil, err
	}
	all := authz.AllKeys()
	out := make([]string, 0, len(all))
	for _, k := range all {
		if narrow != nil && !narrow[k] {
			continue
		}
		if authz.Resolve(set, k, nil) {
			out = append(out, k)
		}
	}
	return out, nil
}

// CanOwnAny resolves an own/any permission pair: the user passes if they hold
// base+".any", or they hold base+".own" and own the target. base is the
// dotted stem (e.g. "requests.cancel"); the caller supplies isOwner because
// ownership depends on the target entity, which authz can't see.
func (s *AuthzService) CanOwnAny(ctx context.Context, userID uuid.UUID, base string, isOwner bool) (bool, error) {
	any, err := s.Can(ctx, userID, base+".any", nil)
	if err != nil {
		return false, err
	}
	if any {
		return true, nil
	}
	if !isOwner {
		return false, nil
	}
	return s.Can(ctx, userID, base+".own", nil)
}

// Bust drops the user's cached grant set so the next check reloads from the
// repo. Call it after any mutation to the user's roles or direct grants.
func (s *AuthzService) Bust(userID uuid.UUID) {
	s.mu.Lock()
	delete(s.cache, userID)
	s.mu.Unlock()
}
