// Package middlewares contains the cross-cutting HTTP gates. ChiJWT and
// ChiSetupMode are wired as chi.Router.Use middleware so they apply once
// per request regardless of whether the route is humachi-shaped or a plain
// chi handler.
package middlewares

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"

	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/service"
)

// ctxKey is a private type so the context value cannot collide with anything
// else in the codebase.
type ctxKey int

const (
	// claimsCtxKey stores the parsed jwt.MapClaims after successful auth.
	claimsCtxKey ctxKey = iota
	// clientIPCtxKey stores the request's client IP (host only, no port).
	clientIPCtxKey
)

// ClaimsFromContext extracts the JWT claims previously stuffed into the
// request context by ChiJWT. Returns nil + false when no claims are present
// (i.e., the request didn't go through the auth middleware, or auth failed).
//
// Usage from a chi or humachi handler:
//
//	claims, ok := middlewares.ClaimsFromContext(r.Context())
func ClaimsFromContext(ctx context.Context) (jwt.MapClaims, bool) {
	v := ctx.Value(claimsCtxKey)
	if v == nil {
		return nil, false
	}
	claims, ok := v.(jwt.MapClaims)
	return claims, ok
}

// withClaims returns ctx with claims attached.
func withClaims(ctx context.Context, claims jwt.MapClaims) context.Context {
	return context.WithValue(ctx, claimsCtxKey, claims)
}

// ChiClientIP stashes the request's client IP (host only) into the context so
// humachi handlers — which never see the *http.Request — can record it on a
// session. It relies on chi's middleware.RealIP having already rewritten
// RemoteAddr from the proxy's X-Forwarded-For/X-Real-IP; behind our own nginx
// that first hop is the real client. It runs on every path (login/refresh are
// JWT-public, so this can't hang off ChiJWT).
func ChiClientIP() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := context.WithValue(r.Context(), clientIPCtxKey, hostOnly(r.RemoteAddr))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ClientIPFromContext returns the client IP ChiClientIP recorded, or nil when
// none was captured — the *string shape drops straight into the nullable
// session ip column.
func ClientIPFromContext(ctx context.Context) *string {
	v, _ := ctx.Value(clientIPCtxKey).(string)
	if v == "" {
		return nil
	}
	return &v
}

// hostOnly strips the port from a "host:port" RemoteAddr. RealIP-rewritten
// values already carry no port (returned as-is); raw TCP addrs are split.
func hostOnly(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}
	return remoteAddr
}

// ChiPrincipal puts an anonymous principal (no user, credential none, door web,
// the User-Agent as client hint) on every request. It runs ahead of ChiJWT,
// which upgrades it to a session or token principal once a credential validates, so
// every request context carries a principal even on public paths.
func ChiPrincipal() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := principal.With(r.Context(), principal.Anonymous(r.UserAgent()))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// UserIDFromContext returns the acting user from the principal ChiJWT put on
// the context, whichever credential authenticated it (a session or an API
// token). The authz gate and the handlers share this one implementation. The
// returned errors are Unauthenticated (no op annotation — callers that want one
// wrap it). Callers that need the session JWT's claims specifically use
// ClaimsFromContext.
func UserIDFromContext(ctx context.Context) (uuid.UUID, error) {
	p, ok := principal.From(ctx)
	if !ok || p.UserID == nil {
		return uuid.Nil, apperrors.Unauthenticatedf("missing credentials")
	}
	return *p.UserID, nil
}

// publicPathSet is the set of exact paths that bypass JWT validation in
// ChiJWT. These mirror the un-authenticated surface: bootstrap probes,
// version, health, login/signup/plex flows, and setup endpoints (which
// must be reachable before a user exists).
//
// Public exact paths:
//   - /health
//   - /api/v1/bootstrap
//   - /api/v1/version
//   - /api/v1/auth/login
//   - /api/v1/auth/signup
//   - /api/v1/auth/accept-invite
//   - /api/v1/auth/plex/start
//   - /api/v1/auth/plex/exchange
//   - /api/v1/auth/refresh
//   - /api/v1/auth/logout
//   - /api/v1/setup/status
//   - /api/v1/setup/initialize
//   - /api/v1/setup/tmdb
//
// The refresh/logout routes are cookie-authed rather than bearer-authed, so they
// bypass the JWT middleware and validate the refresh cookie in the service.
//
// Plus the /dev/* tree is JWT-bypassed when registered (dev env). Matched
// by prefix.
var publicPathSet = map[string]struct{}{
	"/health":                    {},
	"/api/v1/bootstrap":          {},
	"/api/v1/version":            {},
	"/api/v1/auth/login":         {},
	"/api/v1/auth/signup":        {},
	"/api/v1/auth/accept-invite": {},
	"/api/v1/auth/plex/start":    {},
	"/api/v1/auth/plex/exchange": {},
	"/api/v1/auth/refresh":       {},
	"/api/v1/auth/logout":        {},
	"/api/v1/setup/status":       {},
	"/api/v1/setup/initialize":   {},
	"/api/v1/setup/tmdb":         {},
}

// publicPathPrefixes are URL-path prefixes that bypass JWT validation.
// Used for the dev routes (only registered when cfg.Env == "dev").
var publicPathPrefixes = []string{
	"/dev/",
}

// IsPublicPath reports whether the given URL path bypasses JWT validation at
// the chi layer. Exported for the authz coverage test, which asserts the
// huma-layer Public classification (operationPerms) stays aligned with this
// allowlist so the two gates never drift.
func IsPublicPath(path string) bool { return isPublicPath(path) }

// isPublicPath reports whether the given URL path bypasses JWT validation.
// Anything outside /api/v1/* isn't the API surface, so we let it through to
// reach chi's NotFound (or whatever else is mounted).
func isPublicPath(path string) bool {
	if _, ok := publicPathSet[path]; ok {
		return true
	}
	for _, prefix := range publicPathPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return !strings.HasPrefix(path, "/api/v1/")
}

// TokenAuthenticator checks API tokens for ChiJWT. service.APITokenService
// implements it.
type TokenAuthenticator interface {
	// Authenticate returns the user a presented token acts as, or an
	// Unauthenticated error naming why it was refused. tokenID is the id parsed
	// from the token whenever it was well-formed, refused or not.
	Authenticate(ctx context.Context, raw string) (userID, tokenID uuid.UUID, err error)
	// TouchLastUsed records a use of the token.
	TouchLastUsed(ctx context.Context, tokenID uuid.UUID) error
}

// ChiJWT is the chi-shaped auth middleware for the two Bearer credentials.
//
// A Bearer value starting with service.APITokenPrefix is an API token, checked
// by tokens on every request; on success the context carries a token principal
// through the api door. Each refusal is logged at warn with the reason, the
// client ip and the token id, never the secret.
//
// Anything else is a session's access JWT: ChiJWT validates it, attaches its
// claims to the context, and puts on a session principal built from the
// token's sub and sid. A JWT without a sid is refused: every access token is
// bound to a session, so a session principal always names its credential.
//
// Both paths return 401 (RFC 9457 application/problem+json) on missing or
// invalid credentials. Public paths (see publicPathSet / publicPathPrefixes)
// bypass validation entirely: the next handler is invoked with the request
// context unchanged.
func ChiJWT(secret string, tokens TokenAuthenticator, log *logger.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isPublicPath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			authz := r.Header.Get("Authorization")
			if authz == "" || len(authz) < 8 || !strings.HasPrefix(authz, "Bearer ") {
				writeProblem(w, apperrors.Unauthenticatedf("missing bearer token"))
				return
			}
			raw := strings.TrimPrefix(authz, "Bearer ")
			if strings.HasPrefix(raw, service.APITokenPrefix) {
				serveToken(w, r, next, tokens, log, raw)
				return
			}
			tok, err := jwt.Parse(raw, func(t *jwt.Token) (any, error) {
				if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
					return nil, apperrors.Unauthenticatedf("bad token method")
				}
				return []byte(secret), nil
			})
			if err != nil || !tok.Valid {
				writeProblem(w, apperrors.Unauthenticatedf("invalid token"))
				return
			}
			claims, ok := tok.Claims.(jwt.MapClaims)
			if !ok {
				writeProblem(w, apperrors.Unauthenticatedf("invalid claims"))
				return
			}
			userID, sessionID, ok := tokenIdentity(claims)
			if !ok {
				writeProblem(w, apperrors.Unauthenticatedf("invalid token"))
				return
			}
			ctx := withClaims(r.Context(), claims)
			ctx = principal.With(ctx, principal.Session(userID, sessionID, r.UserAgent()))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// serveToken is ChiJWT's API token path.
func serveToken(w http.ResponseWriter, r *http.Request, next http.Handler, tokens TokenAuthenticator, log *logger.Logger, raw string) {
	ctx, err := authenticateToken(r, tokens, log, raw, model.DoorAPI)
	if err != nil {
		writeProblem(w, err)
		return
	}
	next.ServeHTTP(w, r.WithContext(ctx))
}

// ChiAPIToken guards the MCP endpoint: an API token is the only credential it
// takes, so a browser session's JWT is refused. Attach it to the route itself,
// because ChiJWT lets every path outside /api/v1/ through.
//
// A 401 carries WWW-Authenticate, which MCP clients need to recognise it.
func ChiAPIToken(tokens TokenAuthenticator, log *logger.Logger, door model.Door) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || raw == "" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="arrflix"`)
				writeProblem(w, apperrors.Unauthenticatedf("missing API token"))
				return
			}
			ctx, err := r.Context(), error(apperrors.Unauthenticatedf("this endpoint takes an API token"))
			if strings.HasPrefix(raw, service.APITokenPrefix) {
				ctx, err = authenticateToken(r, tokens, log, raw, door)
			}
			if err != nil {
				if apperrors.IsUnauthenticated(err) {
					w.Header().Set("WWW-Authenticate", `Bearer realm="arrflix", error="invalid_token"`)
				}
				writeProblem(w, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// authenticateToken checks an API token and returns the request's context
// carrying a token principal through door.
func authenticateToken(r *http.Request, tokens TokenAuthenticator, log *logger.Logger, raw string, door model.Door) (context.Context, error) {
	ctx := r.Context()
	if tokens == nil {
		return nil, apperrors.Unauthenticatedf("invalid token")
	}
	userID, tokenID, err := tokens.Authenticate(ctx, raw)
	if err != nil {
		if log != nil {
			ev := log.Warn()
			if !apperrors.IsUnauthenticated(err) {
				ev = log.Error()
			}
			ev = ev.Err(err).Str("reason", apperrors.ToProblem(err).Detail)
			if ip := ClientIPFromContext(ctx); ip != nil {
				ev = ev.Str("ip", *ip)
			}
			if tokenID != uuid.Nil {
				ev = ev.Str("token_id", tokenID.String())
			}
			ev.Msg("api token refused")
		}
		return nil, err
	}
	// Best effort: a failure to record the use never fails the request.
	if err := tokens.TouchLastUsed(ctx, tokenID); err != nil && log != nil {
		log.Error().Err(err).Str("token_id", tokenID.String()).Msg("record api token use")
	}
	return principal.With(ctx, principal.Token(userID, tokenID, door, r.UserAgent())), nil
}

// tokenIdentity reads the user (sub) and session (sid) a token was issued for.
// ok is false when either is missing or not a UUID.
func tokenIdentity(claims jwt.MapClaims) (userID, sessionID uuid.UUID, ok bool) {
	sub, _ := claims["sub"].(string)
	sid, _ := claims["sid"].(string)
	userID, err := uuid.Parse(sub)
	if err != nil {
		return uuid.Nil, uuid.Nil, false
	}
	sessionID, err = uuid.Parse(sid)
	if err != nil {
		return uuid.Nil, uuid.Nil, false
	}
	return userID, sessionID, true
}

// ChiSetupMode is the global setup-mode gate. When the system is not
// initialized, only setup routes, /health, and /api/v1/bootstrap are
// allowed; everything else returns 503.
func ChiSetupMode(services *service.Services) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path
			if path == "/health" || path == "/api/v1/bootstrap" {
				next.ServeHTTP(w, r)
				return
			}
			initialized, err := services.Setup.IsInitialized(r.Context())
			if err != nil {
				writeProblem(w, apperrors.Internalf("setup check failed"))
				return
			}
			if !initialized {
				isSetupRoute := strings.HasPrefix(path, "/api/v1/setup/")
				if !isSetupRoute {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusServiceUnavailable)
					_ = json.NewEncoder(w).Encode(map[string]string{
						"error":     "setup required",
						"setup_url": "/api/v1/setup/status",
					})
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// writeProblem renders an apperrors error as RFC 9457 application/problem+json.
func writeProblem(w http.ResponseWriter, err error) {
	pd := apperrors.ToProblem(err)
	w.Header().Set("Content-Type", apperrors.ContentType)
	w.WriteHeader(pd.Status)
	_ = json.NewEncoder(w).Encode(pd)
}
