package indexer

import (
	"regexp"
	"strings"
)

var (
	// linkPattern finds links in free text. A link ends at whitespace or a
	// character that can't be part of one unescaped.
	linkPattern = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>` + "`" + `]+`)
	// magnetPattern finds magnet links, whose trackers can carry passkeys.
	magnetPattern = regexp.MustCompile(`(?i)\bmagnet:\?[^\s"'<>` + "`" + `]*`)
	// btihPattern is the one part of a magnet link kept: its info hash.
	btihPattern = regexp.MustCompile(`(?i)xt=urn:btih:[a-z0-9]+`)
	// secretParamPattern finds a credential given as name=value outside a
	// link, e.g. a request line an upstream quoted without its scheme.
	secretParamPattern = regexp.MustCompile(`(?i)\b(api[_-]?key|apitoken|passkey|access[_-]?token|token|auth|password|passwd|pass|secret|sig|signature)=[^&\s"'<>` + "`" + `]+`)
	// secretHeaderPattern finds a credential header quoted in a message.
	secretHeaderPattern = regexp.MustCompile(`(?i)\b(x-api-key|authorization)(\s*:\s*)(bearer\s+|basic\s+)?[^\s"'<>,;` + "`" + `]+`)
)

// RedactCredentials strips credentials from the links and parameters quoted
// in free text, such as an upstream's error message. A link keeps its scheme,
// host and path, and loses its user info, query and fragment, where indexer
// API keys and passkeys travel. A magnet link keeps only its info hash.
// Credential parameters and headers outside a link keep their name only.
// Pure and total.
func RedactCredentials(text string) string {
	text = magnetPattern.ReplaceAllStringFunc(text, func(link string) string {
		if hash := btihPattern.FindString(link); hash != "" {
			return "magnet:?" + hash
		}
		return "magnet:"
	})
	text = linkPattern.ReplaceAllStringFunc(text, redactLink)
	text = secretParamPattern.ReplaceAllString(text, "$1=[redacted]")
	return secretHeaderPattern.ReplaceAllString(text, "$1$2[redacted]")
}

// redactLink cuts one link down to scheme://host/path. It works on the text
// rather than a parsed URL, so a link an upstream mangled is cut the same way.
func redactLink(link string) string {
	scheme, rest, _ := strings.Cut(link, "://")
	end := strings.IndexAny(rest, "?#")
	if end >= 0 {
		rest = rest[:end]
	}
	authority, path, hasPath := strings.Cut(rest, "/")
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		authority = authority[at+1:]
	}
	out := scheme + "://" + authority
	if hasPath {
		out += "/" + path
	}
	return out
}

// CleanOutcomeError is an upstream message as Arrflix records it: its
// credentials stripped, then capped at MaxOutcomeErrorLen characters. The
// order matters: a link cut in half by the cap could no longer be recognised,
// and would keep part of its key.
func CleanOutcomeError(msg string) string {
	return TruncateOutcomeError(RedactCredentials(msg))
}
