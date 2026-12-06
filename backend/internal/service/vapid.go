package service

import (
	"context"

	"github.com/kyleaupton/arrflix/internal/configmanifest"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/push"
	"github.com/kyleaupton/arrflix/internal/repo"
)

// VAPIDService creates the Web Push VAPID identity. Reading it and sending
// with it is push.Manager.
type VAPIDService struct {
	repo     *repo.Repository
	activity *ActivityService
}

func NewVAPIDService(r *repo.Repository, act *ActivityService) *VAPIDService {
	return &VAPIDService{repo: r, activity: act}
}

// EnsureConfig returns the singleton VAPID config, generating, storing and
// recording a fresh keypair the first time. Call once at boot: it makes the
// keypair a startup invariant so push.Manager never races a missing row, and
// keys are generated exactly once (regenerating would invalidate every
// existing subscription).
func (s *VAPIDService) EnsureConfig(ctx context.Context) (model.VAPIDConfig, error) {
	var out model.VAPIDConfig
	err := s.repo.InTx(ctx, func(r *repo.Repository) error {
		cfg, found, err := r.GetVAPIDConfig(ctx)
		if err != nil || found {
			out = cfg
			return err
		}
		pub, priv, err := push.GenerateKeys()
		if err != nil {
			return err
		}
		if out, err = r.CreateVAPIDConfig(ctx, pub, priv, push.DefaultSubject); err != nil {
			return err
		}
		return s.activity.recordConfigChange(ctx, r, configChange{
			kind:  configmanifest.KindVAPIDConfig,
			id:    out.ID.String(),
			after: configmanifest.SnapshotVAPIDConfig(out),
		})
	})
	return out, err
}
