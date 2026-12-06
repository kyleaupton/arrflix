package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/activity"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/repo"
)

const (
	defaultAccessTTL  = 24 * time.Hour
	defaultSessionTTL = 90 * 24 * time.Hour
	// refreshGrace is how long a just-superseded refresh token stays valid, so a
	// benign multi-tab rotation race leapfrogs instead of tripping reuse detection.
	refreshGrace = time.Minute
)

// SessionService owns the session lifecycle: minting the access JWT + refresh
// token at login, rotating on refresh (with reuse detection), and revocation. The
// refresh token is opaque ("<sessionId>.<secret>"); only sha256(secret) is
// persisted, so a database read can never reconstruct a usable token.
//
// Every lifecycle change records its session.* activity event in the same
// transaction; if recording fails, the change rolls back.
type SessionService struct {
	repo       *repo.Repository
	activity   *ActivityService
	jwtSecret  string
	accessTTL  time.Duration
	sessionTTL time.Duration
}

func NewSessionService(r *repo.Repository, act *ActivityService, jwtSecret string, accessTTL, sessionTTL time.Duration) *SessionService {
	if accessTTL <= 0 {
		accessTTL = defaultAccessTTL
	}
	if sessionTTL <= 0 {
		sessionTTL = defaultSessionTTL
	}
	return &SessionService{repo: r, activity: act, jwtSecret: jwtSecret, accessTTL: accessTTL, sessionTTL: sessionTTL}
}

// Issued is the result of creating or refreshing a session: a short-lived access
// token to send as a Bearer, its expiry, and the opaque refresh token the caller
// stores in the HttpOnly cookie. RefreshToken is only ever returned here — the
// server keeps only its hash.
type Issued struct {
	AccessToken  string
	ExpiresAt    time.Time
	RefreshToken string
	Session      model.Session
}

// SessionMeta is the context captured at login: how the user signed in, and
// the best-effort device context (either may be absent).
type SessionMeta struct {
	Method    activity.SessionMethod
	UserAgent *string
	IP        *string
}

// Create opens a new session for an already-authenticated user and records
// session.created under the new session's principal.
func (s *SessionService) Create(ctx context.Context, user model.User, meta SessionMeta) (Issued, error) {
	const op = "SessionService.Create"
	if !meta.Method.Valid() {
		return Issued{}, apperrors.Internalf("unknown sign-in method %q", meta.Method).Op(op).NotRetryable()
	}
	secret, hash, err := newRefreshSecret()
	if err != nil {
		return Issued{}, apperrors.Internalf("generate refresh secret: %v", err).Op(op)
	}
	var sess model.Session
	err = s.repo.InTx(ctx, func(tx *repo.Repository) error {
		var err error
		sess, err = tx.CreateSession(ctx, repo.CreateSessionParams{
			UserID:           user.ID,
			RefreshHash:      hash,
			RefreshExpiresAt: time.Now().Add(s.sessionTTL),
			UserAgent:        meta.UserAgent,
			IP:               meta.IP,
		})
		if err != nil {
			return err
		}
		actx := principal.With(ctx, principal.Session(user.ID, sess.ID, derefOr(meta.UserAgent)))
		return s.activity.Record(actx, tx, activity.SessionCreated{
			UserID:    user.ID,
			Username:  user.Username,
			SessionID: sess.ID,
			Method:    meta.Method,
			IP:        derefOr(meta.IP),
		})
	})
	if err != nil {
		return Issued{}, err
	}
	return s.issue(sess, user, secret)
}

// Refresh validates the presented refresh token, rotates it, and returns a fresh
// access + refresh token. ip (nil when unknown) refreshes the session's last-seen
// address; userAgent is the presenting client. A token that matches neither the
// current nor the grace-window previous secret is treated as reuse and revokes
// the session.
func (s *SessionService) Refresh(ctx context.Context, rawToken string, ip *string, userAgent string) (Issued, error) {
	sid, secret, ok := splitRefreshToken(rawToken)
	if !ok {
		return Issued{}, apperrors.Unauthenticatedf("invalid refresh token").Op("SessionService.Refresh")
	}
	sess, found, err := s.repo.GetSession(ctx, sid)
	if err != nil {
		return Issued{}, err
	}
	if !found || sess.RevokedAt != nil || time.Now().After(sess.RefreshExpiresAt) {
		return Issued{}, apperrors.Unauthenticatedf("invalid refresh token").Op("SessionService.Refresh")
	}

	h := hashSecret(secret)
	switch {
	case subtle.ConstantTimeCompare(h, sess.RefreshHash) == 1:
		// matches the current secret — normal rotation
	case sess.PrevRefreshHash != nil &&
		subtle.ConstantTimeCompare(h, sess.PrevRefreshHash) == 1 &&
		sess.RotatedAt != nil && time.Since(*sess.RotatedAt) < refreshGrace:
		// matches the just-superseded secret within the grace window — a benign
		// multi-tab race; rotate again so the two tabs leapfrog
	default:
		// reuse / theft — burn the whole session so the real user must re-login.
		// The presented token authenticated nobody, so the event is anonymous
		// whatever principal the request carries.
		err := s.repo.InTx(ctx, func(tx *repo.Repository) error {
			n, err := tx.RevokeSession(ctx, sess.ID)
			if err != nil || n == 0 {
				return err
			}
			user, err := tx.GetUserByID(ctx, sess.UserID)
			if err != nil {
				return err
			}
			actx := principal.With(ctx, principal.Anonymous(userAgent))
			return s.activity.Record(actx, tx, activity.SessionReuseDetected{
				UserID:    user.ID,
				Username:  user.Username,
				SessionID: sess.ID,
				IP:        derefOr(ip),
			})
		})
		if err != nil {
			return Issued{}, err
		}
		return Issued{}, apperrors.Unauthenticatedf("refresh token reuse detected").Op("SessionService.Refresh")
	}

	sessionCtx := principal.With(ctx, principal.Session(sess.UserID, sess.ID, userAgent))

	// A disabled user's session is burned, not just refused, so re-enabling the
	// account never revives it — they sign in again.
	user, err := s.repo.GetUserByID(ctx, sess.UserID)
	if err != nil {
		return Issued{}, err
	}
	if !user.IsActive {
		err := s.repo.InTx(ctx, func(tx *repo.Repository) error {
			n, err := tx.RevokeSession(ctx, sess.ID)
			if err != nil || n == 0 {
				return err
			}
			return s.activity.Record(sessionCtx, tx, activity.SessionRevoked{
				UserID:     user.ID,
				Username:   user.Username,
				SessionIDs: []uuid.UUID{sess.ID},
				Reason:     activity.SessionRevokeDisabled,
			})
		})
		if err != nil {
			return Issued{}, err
		}
		return Issued{}, apperrors.Unauthenticatedf("account is disabled").Op("SessionService.Refresh")
	}

	newSecret, newHash, err := newRefreshSecret()
	if err != nil {
		return Issued{}, apperrors.Internalf("generate refresh secret: %v", err).Op("SessionService.Refresh")
	}
	var (
		rotated model.Session
		updated bool
	)
	err = s.repo.InTx(ctx, func(tx *repo.Repository) error {
		var err error
		rotated, updated, err = tx.RotateSession(ctx, sess.ID, newHash, ip)
		if err != nil || !updated {
			return err
		}
		// Only record a refresh when the source ip moves — routine same-network
		// rotations every access-TTL would otherwise bury the meaningful signal
		// (a session suddenly used from a new location).
		if !ipChanged(sess.IP, ip) {
			return nil
		}
		return s.activity.Record(sessionCtx, tx, activity.SessionRefreshed{
			UserID:    user.ID,
			Username:  user.Username,
			SessionID: sess.ID,
			PrevIP:    derefOr(sess.IP),
			IP:        derefOr(ip),
		})
	})
	if err != nil {
		return Issued{}, err
	}
	if !updated {
		// Revoked between the read above and the rotate.
		return Issued{}, apperrors.Unauthenticatedf("invalid refresh token").Op("SessionService.Refresh")
	}

	return s.issue(rotated, user, newSecret)
}

// RevokeByRefreshToken logs out the session the cookie belongs to. It verifies the
// presented secret matches the session before revoking, so a guessed session id
// cannot force-log-out someone else. Idempotent — an absent/foreign/garbage token
// is a no-op. userAgent is the presenting client.
func (s *SessionService) RevokeByRefreshToken(ctx context.Context, rawToken, userAgent string) error {
	sid, secret, ok := splitRefreshToken(rawToken)
	if !ok {
		return nil
	}
	sess, found, err := s.repo.GetSession(ctx, sid)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	h := hashSecret(secret)
	matches := subtle.ConstantTimeCompare(h, sess.RefreshHash) == 1 ||
		(sess.PrevRefreshHash != nil && subtle.ConstantTimeCompare(h, sess.PrevRefreshHash) == 1)
	if !matches {
		return nil
	}
	sessionCtx := principal.With(ctx, principal.Session(sess.UserID, sid, userAgent))
	return s.repo.InTx(ctx, func(tx *repo.Repository) error {
		n, err := tx.RevokeSession(ctx, sid)
		if err != nil || n == 0 {
			return err
		}
		return s.recordRevoked(sessionCtx, tx, sess.UserID, []uuid.UUID{sid}, activity.SessionRevokeLogout)
	})
}

// ListForUser returns the user's active sessions for the devices UI.
func (s *SessionService) ListForUser(ctx context.Context, userID uuid.UUID) ([]model.Session, error) {
	return s.repo.ListActiveSessionsByUser(ctx, userID)
}

// ListDevicesForUser returns the user's active sessions each joined to its push
// subscription — the unified devices list.
func (s *SessionService) ListDevicesForUser(ctx context.Context, userID uuid.UUID) ([]model.SessionDevice, error) {
	return s.repo.ListActiveSessionDevicesByUser(ctx, userID)
}

// RevokeForUser revokes one of the caller's own sessions. A session that isn't the
// caller's (or doesn't exist) affects 0 rows and is a 404 — it never reveals that
// the id belongs to someone else.
func (s *SessionService) RevokeForUser(ctx context.Context, userID, sessionID uuid.UUID) error {
	return s.repo.InTx(ctx, func(tx *repo.Repository) error {
		n, err := tx.RevokeSessionForUser(ctx, userID, sessionID)
		if err != nil {
			return err
		}
		if n == 0 {
			return apperrors.NotFoundf("session %s not found", sessionID).Op("SessionService.RevokeForUser")
		}
		return s.recordRevoked(ctx, tx, userID, []uuid.UUID{sessionID}, activity.SessionRevokeSingle)
	})
}

// RevokeOthersForUser revokes every active session for the caller except the one
// they're currently on ("log out other devices"). Returns how many it ended.
func (s *SessionService) RevokeOthersForUser(ctx context.Context, userID, keepSessionID uuid.UUID) (int64, error) {
	var ended []uuid.UUID
	err := s.repo.InTx(ctx, func(tx *repo.Repository) error {
		var err error
		ended, err = tx.RevokeOtherSessionsForUser(ctx, userID, keepSessionID)
		if err != nil {
			return err
		}
		return s.recordRevoked(ctx, tx, userID, ended, activity.SessionRevokeOthers)
	})
	if err != nil {
		return 0, err
	}
	return int64(len(ended)), nil
}

// recordRevoked records session.revoked for the sessions of userID that ended,
// under ctx's principal, through the transactional repository tx. Ending no
// sessions records nothing.
func (s *SessionService) recordRevoked(ctx context.Context, tx *repo.Repository, userID uuid.UUID, ended []uuid.UUID, reason activity.SessionRevokeReason) error {
	if len(ended) == 0 {
		return nil
	}
	user, err := tx.GetUserByID(ctx, userID)
	if err != nil {
		return err
	}
	return s.activity.Record(ctx, tx, activity.SessionRevoked{
		UserID:     userID,
		Username:   user.Username,
		SessionIDs: ended,
		Reason:     reason,
	})
}

// SweepTerminal garbage-collects sessions that have been terminal (revoked or
// expired) for longer than retention. Active sessions are never touched — their
// future expiry can't fall before the cutoff. Returns the rows reclaimed.
func (s *SessionService) SweepTerminal(ctx context.Context, retention time.Duration) (int64, error) {
	return s.repo.SweepTerminalSessions(ctx, time.Now().Add(-retention))
}

func (s *SessionService) issue(sess model.Session, user model.User, secret string) (Issued, error) {
	sid := sess.ID
	access, exp, err := signAccessToken(s.jwtSecret, user.ID, user.Email, user.Username, &sid, s.accessTTL)
	if err != nil {
		return Issued{}, apperrors.Internalf("sign access token: %v", err).Op("SessionService.issue")
	}
	return Issued{
		AccessToken:  access,
		ExpiresAt:    exp,
		RefreshToken: sess.ID.String() + "." + secret,
		Session:      sess,
	}, nil
}

// signAccessToken builds a signed HS256 access token. sid is optional (nil for the
// legacy identity-only token the test harness mints); when present it binds the
// token to a session so later phases can scope revocation.
func signAccessToken(secret string, userID uuid.UUID, email *string, username string, sid *uuid.UUID, ttl time.Duration) (string, time.Time, error) {
	now := time.Now()
	exp := now.Add(ttl)
	claims := jwt.MapClaims{
		"sub":   userID.String(),
		"email": email,
		"name":  username,
		"exp":   exp.Unix(),
		"iat":   now.Unix(),
	}
	if sid != nil {
		claims["sid"] = sid.String()
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString([]byte(secret))
	if err != nil {
		return "", time.Time{}, err
	}
	return signed, exp, nil
}

// newRefreshSecret returns a fresh high-entropy refresh secret and its sha256 hash.
func newRefreshSecret() (secret string, hash []byte, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", nil, err
	}
	secret = base64.RawURLEncoding.EncodeToString(buf)
	return secret, hashSecret(secret), nil
}

func hashSecret(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// derefOr returns *p, or "" when p is nil — for folding a nullable ip/user-agent
// into an event's data or principal.
func derefOr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// ipChanged reports whether cur is a new, non-nil address distinct from old. A
// nil cur (this refresh carried no ip) is never a change — it leaves the stored
// address untouched (see RotateSession's COALESCE), so there's nothing to record.
func ipChanged(old, cur *string) bool {
	return cur != nil && (old == nil || *old != *cur)
}

// splitRefreshToken parses the "<sessionId>.<secret>" wire form. A UUID contains
// no '.' and base64url no '.', so a single split is unambiguous.
func splitRefreshToken(raw string) (uuid.UUID, string, bool) {
	i := strings.IndexByte(raw, '.')
	if i <= 0 || i >= len(raw)-1 {
		return uuid.Nil, "", false
	}
	id, err := uuid.Parse(raw[:i])
	if err != nil {
		return uuid.Nil, "", false
	}
	return id, raw[i+1:], true
}
