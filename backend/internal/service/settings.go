package service

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/kyleaupton/arrflix/internal/config"
	"github.com/kyleaupton/arrflix/internal/configmanifest"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/repo"
)

type SettingsService struct {
	repo     *repo.Repository
	activity *ActivityService
	mu       sync.RWMutex
	mem      map[string]any
	// loaded reports whether mem holds every stored setting (GetAll ran), as
	// opposed to only the keys Set has written.
	loaded   bool
	onChange map[string]func(ctx context.Context, val any) error
}

func NewSettingsService(r *repo.Repository, act *ActivityService) *SettingsService {
	return &SettingsService{
		repo:     r,
		activity: act,
		mem:      make(map[string]any),
		onChange: make(map[string]func(ctx context.Context, val any) error),
	}
}

// OnChange registers a callback that fires after a setting change commits.
func (s *SettingsService) OnChange(key string, fn func(ctx context.Context, val any) error) {
	s.onChange[key] = fn
}

// GetAll returns a materialized map of settings with defaults applied and caches it.
func (s *SettingsService) GetAll(ctx context.Context) (map[string]any, error) {
	rows, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(rows))
	for _, it := range rows {
		out[it.Key] = decodeSettingValue(it.Type, it.ValueJSON)
	}
	for k, spec := range configmanifest.Registry {
		if _, ok := out[k]; !ok {
			out[k] = spec.Default
		}
	}
	s.mu.Lock()
	s.mem = out
	s.loaded = true
	s.mu.Unlock()

	// Mask sensitive values in the returned map
	masked := make(map[string]any, len(out))
	for k, v := range out {
		if spec, ok := configmanifest.Registry[k]; ok && spec.Sensitive {
			if str, ok := v.(string); ok && str != "" {
				masked[k] = "********"
			} else {
				masked[k] = v
			}
		} else {
			masked[k] = v
		}
	}
	return masked, nil
}

// GetRaw returns the unmasked value for a single key (from DB or default).
// Used internally for setup status checks and TMDB client init.
func (s *SettingsService) GetRaw(ctx context.Context, key string) (any, error) {
	spec, ok := configmanifest.Registry[key]
	if !ok {
		return nil, apperrors.NotFoundf("unknown setting %q", key).
			Op("SettingsService.GetRaw")
	}

	rows, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, it := range rows {
		if it.Key == key {
			return decodeSettingValue(it.Type, it.ValueJSON), nil
		}
	}
	return spec.Default, nil
}

// APITokensEnabled reports the auth.api_tokens_enabled setting ("API access").
// It reads the in-memory cache, which Set keeps current, so the token
// middleware doesn't query the database on every request; the cache is loaded
// from the database on first use.
func (s *SettingsService) APITokensEnabled(ctx context.Context) (bool, error) {
	const key = "auth.api_tokens_enabled"
	v, err := s.cached(ctx, key)
	if err != nil {
		return false, err
	}
	on, ok := v.(bool)
	if !ok {
		return false, apperrors.Internalf("setting %s is %T, not bool", key, v).Op("SettingsService.APITokensEnabled")
	}
	return on, nil
}

// cached returns key's value from the in-memory cache, loading every setting
// once if the cache hasn't been loaded yet.
func (s *SettingsService) cached(ctx context.Context, key string) (any, error) {
	s.mu.RLock()
	v, ok := s.mem[key]
	loaded := s.loaded
	s.mu.RUnlock()
	if ok {
		return v, nil
	}
	if !loaded {
		if _, err := s.GetAll(ctx); err != nil {
			return nil, err
		}
		s.mu.RLock()
		v, ok = s.mem[key]
		s.mu.RUnlock()
		if ok {
			return v, nil
		}
	}
	spec, ok := configmanifest.Registry[key]
	if !ok {
		return nil, apperrors.Internalf("unknown setting %q", key).Op("SettingsService.cached").NotRetryable()
	}
	return spec.Default, nil
}

// SeedDefaults seeds settings from environment variables if not already in the DB.
func (s *SettingsService) SeedDefaults(ctx context.Context, cfg *config.Config) error {
	if cfg.TmdbAPIKey != "" {
		raw, err := s.GetRaw(ctx, "tmdb.api_key")
		if err != nil {
			return err
		}
		if str, ok := raw.(string); ok && str == "" {
			if err := s.Set(ctx, "tmdb.api_key", cfg.TmdbAPIKey); err != nil {
				return err
			}
		}
	}
	return nil
}

// GetUserRegion returns the user's region code for watch provider lookups.
// TODO: Make this configurable via user settings.
func (s *SettingsService) GetUserRegion(ctx context.Context) string {
	return "US"
}

func (s *SettingsService) Set(ctx context.Context, key string, val any) error {
	spec, ok := configmanifest.Registry[key]
	if !ok {
		return apperrors.NotFoundf("unknown setting %q", key).
			Op("SettingsService.Set")
	}
	var (
		typ = string(spec.Type)
		b   []byte
		err error
	)
	switch spec.Type {
	case configmanifest.SettingText:
		if _, ok := val.(string); !ok {
			return apperrors.Validation("invalid setting",
				apperrors.Field("body.value", "must be text"),
			).Op("SettingsService.Set")
		}
	case configmanifest.SettingBool:
		if _, ok := val.(bool); !ok {
			return apperrors.Validation("invalid setting",
				apperrors.Field("body.value", "must be boolean"),
			).Op("SettingsService.Set")
		}
	case configmanifest.SettingInt:
		switch t := val.(type) {
		case float64:
			val = int64(t)
		case int:
			val = int64(t)
		case int64:
		default:
			return apperrors.Validation("invalid setting",
				apperrors.Field("body.value", "must be integer"),
			).Op("SettingsService.Set")
		}
	case configmanifest.SettingJSON:
		// any
	}
	// Value-level validation for specific settings
	if key == "auth.signup_strategy" {
		v, _ := val.(string)
		if v != "invite_only" && v != "open" {
			return apperrors.Validation("invalid setting",
				apperrors.Field("body.value", "auth.signup_strategy must be 'invite_only' or 'open'"),
			).Op("SettingsService.Set")
		}
	}
	if b, err = json.Marshal(val); err != nil {
		return apperrors.Internalf("marshal setting value: %v", err).Op("SettingsService.Set")
	}
	err = s.repo.InTx(ctx, func(r *repo.Repository) error {
		c := configChange{kind: configmanifest.KindSetting, id: key, name: key}
		before, found, err := r.GetSettingForUpdate(ctx, key)
		if err != nil {
			return err
		}
		if found {
			c.before = configmanifest.SnapshotSetting(key, decodeSettingValue(before.Type, before.ValueJSON))
		}
		if err := r.Upsert(ctx, key, typ, b); err != nil {
			return err
		}
		after, err := r.Get(ctx, key)
		if err != nil {
			return err
		}
		c.after = configmanifest.SnapshotSetting(key, decodeSettingValue(after.Type, after.ValueJSON))
		return s.activity.recordConfigChange(ctx, r, c)
	})
	if err != nil {
		return err
	}

	// The change is committed and recorded; a hook error below is returned
	// but doesn't undo it.
	s.mu.Lock()
	s.mem[key] = val
	s.mu.Unlock()

	if fn, ok := s.onChange[key]; ok {
		if err := fn(ctx, val); err != nil {
			return err
		}
	}
	return nil
}

// decodeSettingValue decodes a stored setting value as its declared type.
func decodeSettingValue(typ string, raw []byte) any {
	switch typ {
	case string(configmanifest.SettingText):
		var v string
		_ = json.Unmarshal(raw, &v)
		return v
	case string(configmanifest.SettingBool):
		var v bool
		_ = json.Unmarshal(raw, &v)
		return v
	case string(configmanifest.SettingInt):
		var v int64
		_ = json.Unmarshal(raw, &v)
		return v
	default:
		var v any
		_ = json.Unmarshal(raw, &v)
		return v
	}
}
