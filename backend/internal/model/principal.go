package model

import "github.com/google/uuid"

// CredentialKind is what authenticated a principal. Only the credential and
// the door are trusted parts of a principal; the client hint is self-reported.
type CredentialKind string

const (
	// CredentialNone is an unauthenticated web caller.
	CredentialNone CredentialKind = "none"
	// CredentialSession is a browser session (user_session row).
	CredentialSession CredentialKind = "session"
	// CredentialSystem is Arrflix acting on its own behalf.
	CredentialSystem CredentialKind = "system"
	// CredentialToken is an API token (api_token row).
	CredentialToken CredentialKind = "token"
)

// Door is where a principal entered Arrflix.
type Door string

const (
	DoorWeb    Door = "web"
	DoorAPI    Door = "api"
	DoorMCP    Door = "mcp"
	DoorSystem Door = "system"
)

// Principal is who is acting, and through what. It travels in the request or
// job context (see internal/principal) and attributes every activity event.
//
// Anonymous and system principals both have no user. They differ in credential
// and door: anonymous is credential none through the web door; the system is
// credential system through the system door.
type Principal struct {
	// UserID is the acting user; nil for the system and for anonymous callers.
	UserID *uuid.UUID
	// Credential is what authenticated the principal.
	Credential CredentialKind
	// CredentialID identifies the credential (the session id for a session
	// principal, the token id for a token principal); nil for none and system.
	CredentialID *uuid.UUID
	// Door is where the principal entered.
	Door Door
	// Client is the self-reported client hint: the User-Agent for web callers,
	// the component name for the system. Display only; may be empty.
	Client string
}
