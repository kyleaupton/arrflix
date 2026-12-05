package downloader

import "errors"

// IsUnreachable reports whether err means the downloader itself could not be
// reached or could not act — it is down, restarting, or refusing Arrflix's
// credentials — as opposed to having judged the request (a 4xx rejection of a
// torrent). A job that hits an unreachable downloader is retried indefinitely
// and never blocklists its release; the release was never looked at.
//
// Only errors marked by the downloader layer count: an error in the chain whose
// Unreachable method reports true. Client implementations mark failures of their
// own API (transport errors via MarkUnreachable, 5xx, auth). A network error from
// anything else — fetching a release's torrent file from an indexer, say — is
// deliberately not an outage: it says nothing about the downloader.
func IsUnreachable(err error) bool {
	var marked interface{ Unreachable() bool }
	return errors.As(err, &marked) && marked.Unreachable()
}

// MarkUnreachable wraps err so IsUnreachable reports true for it. Clients use it
// on transport failures talking to the downloader's own API.
func MarkUnreachable(err error) error {
	if err == nil {
		return nil
	}
	return &unreachableError{err}
}

type unreachableError struct{ err error }

func (e *unreachableError) Error() string     { return e.err.Error() }
func (e *unreachableError) Unwrap() error     { return e.err }
func (e *unreachableError) Unreachable() bool { return true }

// LoginCause is how a client's login to its downloader failed.
type LoginCause string

const (
	// LoginRejected: the downloader answered and turned the credentials down.
	LoginRejected LoginCause = "rejected"
	// LoginBanned: the downloader refuses to consider a login from Arrflix at
	// all, typically after too many failed ones.
	LoginBanned LoginCause = "banned"
	// LoginUnreachable: no answer to judge — a transport failure or a
	// response that isn't the downloader's login verdict.
	LoginUnreachable LoginCause = "unreachable"
)

// LoginError is a client's failed login. Message is written for the operator
// and is what the connection test, the downloader list and the path check show;
// Err is the underlying failure, when there is one.
type LoginError struct {
	Cause   LoginCause
	Message string
	Err     error
}

func (e *LoginError) Error() string {
	if e.Err != nil {
		return e.Message + " (" + e.Err.Error() + ")"
	}
	return e.Message
}

func (e *LoginError) Unwrap() error { return e.Err }

// Unreachable: a downloader Arrflix can't log in to is unusable, and says
// nothing about any release, so jobs that hit it stay retryable.
func (e *LoginError) Unreachable() bool { return true }

// Refused reports whether the downloader turned the login away. Logging in
// again with the same credentials can't succeed, and repeated failures are
// what get Arrflix's address banned.
func (e *LoginError) Refused() bool { return e.Cause == LoginRejected || e.Cause == LoginBanned }

// AsLoginError returns the LoginError in err's chain, if any.
func AsLoginError(err error) (*LoginError, bool) {
	var le *LoginError
	if errors.As(err, &le) {
		return le, true
	}
	return nil, false
}

// LoginRefuser is implemented by clients that stop logging in on their own once
// their downloader has refused them. LoginRefusal returns that refusal, or nil
// while the client may still log in.
type LoginRefuser interface {
	LoginRefusal() *LoginError
}
