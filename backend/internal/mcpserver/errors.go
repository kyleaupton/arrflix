package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kyleaupton/arrflix/internal/authz"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
)

// Untrusted is text from outside Arrflix: a release name, an upstream's
// message, a title. It only ever appears as the value of its own field, never
// inside a sentence Arrflix wrote.
type Untrusted string

const (
	maxUpstreamMessage = 500
	maxName            = 300
)

func untrusted(s string, limit int) Untrusted {
	if r := []rune(s); len(r) > limit {
		return Untrusted(string(r[:limit]) + "…")
	}
	return Untrusted(s)
}

func untrustedPtr(s *string, limit int) Untrusted {
	if s == nil {
		return ""
	}
	return untrusted(*s, limit)
}

// withHint adds where to find the right id to a NotFound error, and leaves any
// other error alone.
func withHint(err error, hint string) error {
	if !apperrors.IsNotFound(err) {
		return err
	}
	return apperrors.Wrap(err, "%s; %s", err.Error(), hint)
}

const kindTimeout = "timeout"

// toolError is the structuredContent of a failed tool call.
type toolError struct {
	Kind            string                 `json:"kind"`
	Detail          string                 `json:"detail"`
	Fields          []apperrors.FieldError `json:"fields,omitempty"`
	Retryable       bool                   `json:"retryable"`
	UpstreamMessage Untrusted              `json:"upstream_message,omitempty"`
	RequestID       string                 `json:"request_id,omitempty"`
}

func (e toolError) result() *mcp.CallToolResult {
	raw, err := json.Marshal(e)
	if err != nil {
		raw = []byte(`{"kind":"internal","detail":"an internal error occurred","retryable":false}`)
	}
	return &mcp.CallToolResult{
		IsError:           true,
		StructuredContent: json.RawMessage(raw),
		Content:           []mcp.Content{&mcp.TextContent{Text: string(raw)}},
	}
}

// errorResult turns a tool's error into a result the model can act on, and
// logs the ones whose cause it hides.
func (s *server) errorResult(ctx context.Context, tool string, err error) *mcp.CallToolResult {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return toolError{
			Kind:      kindTimeout,
			Detail:    fmt.Sprintf("%s didn't finish within %s", tool, s.timeout),
			Retryable: true,
		}.result()
	}
	e := describeError(err)
	if e.Kind == string(apperrors.KindInternal) {
		e.RequestID = uuid.NewString()
		s.log.Error().Err(err).Str("op", apperrors.OpOf(err)).Str("tool", tool).Str("request_id", e.RequestID).Msg("mcp tool failed")
	}
	return e.result()
}

func describeError(err error) toolError {
	e := toolError{Kind: string(apperrors.KindOf(err)), Detail: err.Error(), Retryable: apperrors.IsRetryable(err)}
	switch apperrors.KindOf(err) {
	case apperrors.KindUnspecified, apperrors.KindInternal:
		e.Kind = string(apperrors.KindInternal)
		e.Detail = "an internal error occurred; request_id finds it in Arrflix's log"
	case apperrors.KindBadGateway:
		e.Detail = "a service Arrflix depends on failed; upstream_message says which, and what it said"
		e.UpstreamMessage = untrusted(err.Error(), maxUpstreamMessage)
	case apperrors.KindValidation:
		for _, f := range apperrors.FieldsOf(err) {
			f.Location = strings.TrimPrefix(strings.TrimPrefix(f.Location, "body."), "query.")
			e.Fields = append(e.Fields, f)
		}
	}
	return e
}

// forbiddenResult names the missing keys, which REST never does: the caller
// holds a token, and knowing the key is how the token gets fixed.
func forbiddenResult(missing []string) *mcp.CallToolResult {
	e := toolError{Kind: string(apperrors.KindForbidden), Detail: "this tool isn't available to any token"}
	if len(missing) > 0 {
		e.Detail = fmt.Sprintf("this token lacks %s. Token presets that include it: %s. If the token already has one of those, its user doesn't have the permission.",
			strings.Join(missing, ", "), strings.Join(presetsWith(missing), ", "))
	}
	return e.result()
}

func presetsWith(keys []string) []string {
	var out []string
	for _, p := range []model.APITokenPreset{model.APITokenPresetReadOnly, model.APITokenPresetRules, model.APITokenPresetFull} {
		preset, _ := authz.PresetKeys(p)
		all := true
		for _, k := range keys {
			all = all && preset[k]
		}
		if all {
			out = append(out, string(p))
		}
	}
	return out
}
