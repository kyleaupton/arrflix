// Package principal carries the acting model.Principal through a context.
//
// HTTP middleware puts an anonymous, session or token principal on every request;
// cmd/api wraps each background context root in a system principal. Services
// read it with From, so attributing work needs no signature changes.
package principal

import (
	"context"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/model"
)

type ctxKey struct{}

// With returns ctx carrying p, replacing any principal ctx already carried.
func With(ctx context.Context, p model.Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// From returns the principal ctx carries. false means none was set, which for
// any write that records activity is a bug, not a system action.
func From(ctx context.Context) (model.Principal, bool) {
	p, ok := ctx.Value(ctxKey{}).(model.Principal)
	return p, ok
}

// Session is a user acting through a browser session over the web door.
// client is the User-Agent.
func Session(userID, sessionID uuid.UUID, client string) model.Principal {
	return model.Principal{
		UserID:       &userID,
		Credential:   model.CredentialSession,
		CredentialID: &sessionID,
		Door:         model.DoorWeb,
		Client:       client,
	}
}

// Token is a user acting through one of their API tokens. door is where the
// token was presented (the REST API, or MCP); client is the User-Agent. What the
// principal may do is the user's keys narrowed to the token's preset, which
// AuthzService looks up by tokenID.
func Token(userID, tokenID uuid.UUID, door model.Door, client string) model.Principal {
	return model.Principal{
		UserID:       &userID,
		Credential:   model.CredentialToken,
		CredentialID: &tokenID,
		Door:         door,
		Client:       client,
	}
}

// Anonymous is an unauthenticated web caller. client is the User-Agent.
func Anonymous(client string) model.Principal {
	return model.Principal{
		Credential: model.CredentialNone,
		Door:       model.DoorWeb,
		Client:     client,
	}
}

// System is Arrflix acting on its own behalf; component names the part doing
// it ("startup", "import-worker", …).
//
// Only cmd/api (where background context roots are created), the testapp
// harness that boots the app the same way, and tests may call this;
// TestSystemCallers enforces it. Anywhere else, code acts as whatever principal
// its context already carries.
func System(component string) model.Principal {
	return model.Principal{
		Credential: model.CredentialSystem,
		Door:       model.DoorSystem,
		Client:     component,
	}
}
