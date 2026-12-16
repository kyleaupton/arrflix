package mcpserver

import (
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kyleaupton/arrflix/internal/authz"
)

// capabilityKind is what sort of thing an agent asks for. Resources, prompts
// and skills get their own kind when the first one is added.
type capabilityKind string

const kindTool capabilityKind = "tool"

type capability struct {
	kind capabilityKind
	name string
}

// requirements maps every capability to the permission keys it needs, all of
// them. One that is missing here, or lists no keys, is denied; the coverage
// test fails the build for either.
var requirements = map[capability][]string{
	{kindTool, "get_configuration"}: {
		authz.AdminRulesRead, authz.AdminDownloadersRead, authz.AdminSettingsRead, authz.LibraryRead,
	},
	{kindTool, "simulate_quality"}:           {authz.AdminRulesRead},
	{kindTool, "simulate_routing"}:           {authz.AdminRulesRead},
	{kindTool, "search_library"}:             {authz.LibraryRead},
	{kindTool, "get_title"}:                  {authz.LibraryRead, authz.JobsRead},
	{kindTool, "get_search_history"}:         {authz.JobsRead},
	{kindTool, "list_configuration_changes"}: {authz.ActivityRead},
	{kindTool, "create_quality_profile"}:     {authz.AdminRulesWrite},
	{kindTool, "update_quality_profile"}:     {authz.AdminRulesWrite},
	{kindTool, "delete_quality_profile"}:     {authz.AdminRulesWrite},
	{kindTool, "create_custom_format"}:       {authz.AdminRulesWrite},
	{kindTool, "update_custom_format"}:       {authz.AdminRulesWrite},
	{kindTool, "delete_custom_format"}:       {authz.AdminRulesWrite},
	{kindTool, "create_routing_rule"}:        {authz.AdminRulesWrite},
	{kindTool, "update_routing_rule"}:        {authz.AdminRulesWrite},
	{kindTool, "delete_routing_rule"}:        {authz.AdminRulesWrite},
	{kindTool, "create_name_template"}:       {authz.AdminRulesWrite},
	{kindTool, "update_name_template"}:       {authz.AdminRulesWrite},
	{kindTool, "delete_name_template"}:       {authz.AdminRulesWrite},
	{kindTool, "update_tier_binding"}:        {authz.AdminRulesWrite},
	{kindTool, "reorder_routing_rules"}:      {authz.AdminRulesWrite},
	{kindTool, "undo_changes"}:               {authz.AdminRulesWrite},
}

// check reports whether held satisfies c's requirement, and which keys are
// missing when it doesn't.
func check(c capability, held map[string]bool) (missing []string, ok bool) {
	keys := requirements[c]
	if len(keys) == 0 {
		return nil, false
	}
	for _, k := range keys {
		if !held[k] {
			missing = append(missing, k)
		}
	}
	return missing, len(missing) == 0
}

type verb struct{ readOnly, destructive bool }

// verbs are the words a tool name may start with, and what each promises.
var verbs = map[string]verb{
	"get":      {readOnly: true},
	"list":     {readOnly: true},
	"search":   {readOnly: true},
	"explain":  {readOnly: true},
	"simulate": {readOnly: true},
	"create":   {},
	"update":   {},
	"reorder":  {},
	"delete":   {destructive: true},
	"undo":     {destructive: true},
}

// annotationsFor panics on an unknown verb: tools are registered at startup,
// so a misnamed one never ships.
func annotationsFor(tool string) *mcp.ToolAnnotations {
	word, _, _ := strings.Cut(tool, "_")
	v, ok := verbs[word]
	if !ok {
		panic("mcpserver: tool " + tool + " doesn't start with a known verb")
	}
	openWorld := false
	return &mcp.ToolAnnotations{ReadOnlyHint: v.readOnly, DestructiveHint: &v.destructive, OpenWorldHint: &openWorld}
}
