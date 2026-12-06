package activity

import (
	"fmt"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/model"
)

// Session lifecycle kinds. The user is always the primary subject and the
// sessions concerned are related subjects; the actor comes from the principal
// the producer records under.
const (
	KindSessionCreated       = "session.created"
	KindSessionRefreshed     = "session.refreshed"
	KindSessionRevoked       = "session.revoked"
	KindSessionReuseDetected = "session.reuse_detected"
)

// SessionMethod is how a user signed in to open a session.
type SessionMethod string

const (
	SessionMethodPassword SessionMethod = "password"
	SessionMethodPlex     SessionMethod = "plex"
	SessionMethodSignup   SessionMethod = "signup"
	SessionMethodInvite   SessionMethod = "invite"
)

// Valid reports whether m is one of the declared sign-in methods.
func (m SessionMethod) Valid() bool {
	switch m {
	case SessionMethodPassword, SessionMethodPlex, SessionMethodSignup, SessionMethodInvite:
		return true
	}
	return false
}

// SessionRevokeReason says why sessions ended.
type SessionRevokeReason string

const (
	// SessionRevokeLogout: the user logged out of the session they were on.
	SessionRevokeLogout SessionRevokeReason = "logout"
	// SessionRevokeSingle: one device revoked from the devices list.
	SessionRevokeSingle SessionRevokeReason = "single"
	// SessionRevokeOthers: "log out other devices".
	SessionRevokeOthers SessionRevokeReason = "others"
	// SessionRevokeDisabled: the user's account is disabled.
	SessionRevokeDisabled SessionRevokeReason = "disabled"
)

func sessionSubjects(userID uuid.UUID, sessionIDs ...uuid.UUID) []model.ActivitySubject {
	out := make([]model.ActivitySubject, 0, 1+len(sessionIDs))
	out = append(out, Primary(SubjectUser, ID(userID)))
	for _, sid := range sessionIDs {
		out = append(out, Related(SubjectSession, ID(sid)))
	}
	return out
}

// SessionCreated records a user signing in and opening a session.
type SessionCreated struct {
	UserID    uuid.UUID
	Username  string
	SessionID uuid.UUID
	Method    SessionMethod
	IP        string
}

func (SessionCreated) Kind() string                 { return KindSessionCreated }
func (SessionCreated) Retention() Retention         { return RetentionAuthentication }
func (SessionCreated) Evidence() *model.EvidenceRef { return nil }
func (e SessionCreated) Summary() string {
	return fmt.Sprintf("%s signed in (%s)", e.Username, e.Method)
}
func (e SessionCreated) Subjects() []model.ActivitySubject {
	return sessionSubjects(e.UserID, e.SessionID)
}
func (e SessionCreated) Data() any {
	return struct {
		Method SessionMethod `json:"method"`
		IP     string        `json:"ip,omitempty"`
	}{e.Method, e.IP}
}

// SessionRefreshed records a session renewing its tokens from a new address.
type SessionRefreshed struct {
	UserID    uuid.UUID
	Username  string
	SessionID uuid.UUID
	PrevIP    string
	IP        string
}

func (SessionRefreshed) Kind() string                 { return KindSessionRefreshed }
func (SessionRefreshed) Retention() Retention         { return RetentionAuthentication }
func (SessionRefreshed) Evidence() *model.EvidenceRef { return nil }
func (e SessionRefreshed) Summary() string {
	return fmt.Sprintf("%s's session was used from a new address", e.Username)
}
func (e SessionRefreshed) Subjects() []model.ActivitySubject {
	return sessionSubjects(e.UserID, e.SessionID)
}
func (e SessionRefreshed) Data() any {
	return struct {
		PrevIP string `json:"prev_ip,omitempty"`
		IP     string `json:"ip,omitempty"`
	}{e.PrevIP, e.IP}
}

// SessionRevoked records one or more of a user's sessions ending. SessionIDs
// lists every session that ended; a revoke that ends none records nothing.
type SessionRevoked struct {
	UserID     uuid.UUID
	Username   string
	SessionIDs []uuid.UUID
	Reason     SessionRevokeReason
}

func (SessionRevoked) Kind() string                 { return KindSessionRevoked }
func (SessionRevoked) Retention() Retention         { return RetentionAuthentication }
func (SessionRevoked) Evidence() *model.EvidenceRef { return nil }
func (e SessionRevoked) Summary() string {
	if len(e.SessionIDs) == 1 {
		return fmt.Sprintf("A session of %s ended (%s)", e.Username, e.Reason)
	}
	return fmt.Sprintf("%d sessions of %s ended (%s)", len(e.SessionIDs), e.Username, e.Reason)
}
func (e SessionRevoked) Subjects() []model.ActivitySubject {
	return sessionSubjects(e.UserID, e.SessionIDs...)
}
func (e SessionRevoked) Data() any {
	return struct {
		Reason SessionRevokeReason `json:"reason"`
	}{e.Reason}
}

// SessionReuseDetected records a superseded refresh token being presented,
// which ends the session. It is recorded under an anonymous principal: the
// presented token authenticated nobody.
type SessionReuseDetected struct {
	UserID    uuid.UUID
	Username  string
	SessionID uuid.UUID
	IP        string
}

func (SessionReuseDetected) Kind() string                 { return KindSessionReuseDetected }
func (SessionReuseDetected) Retention() Retention         { return RetentionAuthentication }
func (SessionReuseDetected) Evidence() *model.EvidenceRef { return nil }
func (e SessionReuseDetected) Summary() string {
	return fmt.Sprintf("A reused refresh token ended a session of %s", e.Username)
}
func (e SessionReuseDetected) Subjects() []model.ActivitySubject {
	return sessionSubjects(e.UserID, e.SessionID)
}
func (e SessionReuseDetected) Data() any {
	return struct {
		IP string `json:"ip,omitempty"`
	}{e.IP}
}
