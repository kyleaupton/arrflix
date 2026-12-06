package middlewares

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
)

const testSecret = "test-secret"

func signed(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	claims["exp"] = time.Now().Add(time.Hour).Unix()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// serve runs a request through ChiPrincipal → ChiJWT and reports the status and
// the principal the handler saw (nil when the handler wasn't reached).
func serve(t *testing.T, path, token string) (int, *model.Principal) {
	t.Helper()
	var seen *model.Principal
	h := ChiPrincipal()(ChiJWT(testSecret, nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, ok := principal.From(r.Context()); ok {
			seen = &p
		}
		w.WriteHeader(http.StatusNoContent)
	})))
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("User-Agent", "test-agent")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, seen
}

func TestPrincipalMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("public path is anonymous", func(t *testing.T) {
		t.Parallel()
		code, p := serve(t, "/api/v1/auth/login", "")
		if code != http.StatusNoContent || p == nil {
			t.Fatalf("status %d, principal %v", code, p)
		}
		if p.UserID != nil || p.Credential != model.CredentialNone || p.Door != model.DoorWeb || p.Client != "test-agent" {
			t.Fatalf("not anonymous: %+v", p)
		}
	})

	t.Run("valid token is a session principal", func(t *testing.T) {
		t.Parallel()
		uid, sid := uuid.New(), uuid.New()
		code, p := serve(t, "/api/v1/media", signed(t, jwt.MapClaims{"sub": uid.String(), "sid": sid.String()}))
		if code != http.StatusNoContent || p == nil {
			t.Fatalf("status %d, principal %v", code, p)
		}
		if p.Credential != model.CredentialSession || p.Door != model.DoorWeb ||
			p.UserID == nil || *p.UserID != uid || p.CredentialID == nil || *p.CredentialID != sid ||
			p.Client != "test-agent" {
			t.Fatalf("wrong session principal: %+v", p)
		}
	})

	t.Run("token without sid is refused", func(t *testing.T) {
		t.Parallel()
		code, p := serve(t, "/api/v1/media", signed(t, jwt.MapClaims{"sub": uuid.NewString()}))
		if code != http.StatusUnauthorized || p != nil {
			t.Fatalf("status %d, handler reached: %v", code, p != nil)
		}
	})

	t.Run("invalid token is refused before any handler", func(t *testing.T) {
		t.Parallel()
		code, p := serve(t, "/api/v1/media", "not-a-jwt")
		if code != http.StatusUnauthorized || p != nil {
			t.Fatalf("status %d, handler reached: %v", code, p != nil)
		}
	})
}
