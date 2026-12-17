package service

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
)

func TestSearchNowRefusal(t *testing.T) {
	t.Parallel()
	hold := func(h string) *string { return &h }
	for _, tc := range []struct {
		name   string
		status model.WantStatus
		hold   *string
		says   string // empty: accepted
	}{
		{"pending", model.WantPending, nil, ""},
		{"needs pick", model.WantPending, hold(model.WantHoldNeedsPick), "manual pick"},
		{"proposed", model.WantSearching, hold(model.WantHoldProposed), "approval"},
		{"searching", model.WantSearching, nil, "already searching"},
		{"grabbed", model.WantGrabbed, nil, "sent to the downloader"},
		{"downloading", model.WantDownloading, nil, "downloading"},
		{"imported", model.WantImported, nil, "importing"},
		{"available", model.WantAvailable, nil, "already available"},
		{"failed", model.WantFailed, nil, "failed"},
		{"canceled", model.WantCanceled, nil, "cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := searchNowRefusal(model.Want{ID: uuid.New(), Status: string(tc.status), Hold: tc.hold})
			if tc.says == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("accepted, want a conflict")
			}
			if !apperrors.IsConflict(err) {
				t.Errorf("kind = %v, want conflict", apperrors.KindOf(err))
			}
			if !strings.Contains(err.Error(), tc.says) {
				t.Errorf("error = %q, want it to say %q", err.Error(), tc.says)
			}
		})
	}
}

func TestSearchNowLimit(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { v := now.Add(d); return &v }

	if err := searchNowLimit(model.Want{}, now); err != nil {
		t.Errorf("never requested: %v", err)
	}
	if err := searchNowLimit(model.Want{SearchRequestedAt: at(-SearchNowInterval)}, now); err != nil {
		t.Errorf("requested exactly %s ago: %v", SearchNowInterval, err)
	}

	err := searchNowLimit(model.Want{SearchRequestedAt: at(-2*time.Minute - 500*time.Millisecond)}, now)
	if err == nil || !apperrors.IsConflict(err) {
		t.Fatalf("requested 2m30s ago: %v, want a conflict", err)
	}
	// 12:00 - 2m0.5s + 5m = 12:02:59.5, rounded up to the second.
	if !strings.Contains(err.Error(), "2026-12-17T12:03:00Z") {
		t.Errorf("error = %q, want it to name 2026-12-17T12:03:00Z", err.Error())
	}
}
