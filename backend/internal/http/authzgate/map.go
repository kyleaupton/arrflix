package authzgate

import (
	"github.com/kyleaupton/arrflix/internal/authz"
	"github.com/kyleaupton/arrflix/internal/model"
)

// operationPerms maps every huma operation ID to its authorization requirement.
// It is the single source of truth the fail-closed gate keys on: an operation
// absent from this map is denied (403), and the coverage test (map_test.go)
// fails CI naming any unclassified — or stale — entry.
//
// Grouped by requirement. A few assignments are judgment calls worth stating:
//   - The acquisition-operator surface (proposals-*, tracking-proposals,
//     download-candidates-*, tracking-{set-autonomy,retry}, wants-{cancel,search-now}) maps
//     to jobs.manage: admin holds it and requester doesn't, so access is
//     correct without a dedicated acquisition.manage key (a possible later
//     addition).
//   - tracking-requesters maps to requests.view.any: who asked for a title is
//     the same authority as seeing the whole request queue, so a requester
//     cannot list the other users sharing a tracking.
//   - filesystem-browse maps to library.write (operator-only server-FS browse).
//   - Managing API tokens, sessions and passwords is session-only: an API
//     token gets 403 there whatever its preset, so a leaked token can't mint a
//     replacement for itself or take over the account.
var operationPerms = map[string]requirement{
	// ----- Public (gate skips; must match middlewares.publicPathSet) -----
	"auth-login":         authPublic(),
	"auth-signup":        authPublic(),
	"auth-accept-invite": authPublic(),
	"auth-plex-exchange": authPublic(),
	"auth-refresh":       authPublic(),
	"auth-logout":        authPublic(),
	"health-check":       authPublic(),
	"bootstrap-get":      authPublic(),
	"version-get":        authPublic(),
	"setup-status":       authPublic(),
	"setup-initialize":   authPublic(),
	"setup-tmdb":         authPublic(),

	// ----- Authenticated (valid login, no permission key) -----
	"auth-me":                       authUser(),
	"sessions-list":                 sessionOnly(authUser()),
	"sessions-revoke":               sessionOnly(authUser()),
	"sessions-revoke-all":           sessionOnly(authUser()),
	"users-get-profile":             authUser(),
	"users-update-profile":          authUser(),
	"users-update-profile-password": sessionOnly(authUser()),
	"events-stream":                 authUser(),
	"events-subscriptions-list":     authUser(),
	"events-subscriptions-add":      authUser(),
	"events-subscriptions-remove":   authUser(),
	"notifications-list":            authUser(),
	"notifications-unread-count":    authUser(),
	"notifications-mark-read":       authUser(),
	"notifications-mark-all-read":   authUser(),
	"notification-preferences-get":  authUser(),
	"notification-preferences-set":  authUser(),
	"push-public-key":               authUser(),
	"push-subscribe":                authUser(),
	"push-remove":                   authUser(),
	"push-test":                     authUser(),

	// ----- admin.users.manage -----
	"users-list":                    perm(authz.AdminUsersManage),
	"users-get":                     perm(authz.AdminUsersManage),
	"users-update":                  perm(authz.AdminUsersManage),
	"users-delete":                  perm(authz.AdminUsersManage),
	"users-update-password":         sessionOnly(perm(authz.AdminUsersManage)),
	"users-assign-role":             perm(authz.AdminUsersManage),
	"users-update-request-settings": perm(authz.AdminUsersManage),
	"invites-list":                  perm(authz.AdminUsersManage),
	"invites-create":                perm(authz.AdminUsersManage),
	"invites-delete":                perm(authz.AdminUsersManage),
	"roles-list":                    perm(authz.AdminUsersManage),

	// ----- api_tokens.manage.own (session only, see header) -----
	"api-tokens-list":       sessionOnly(perm(authz.APITokensManageOwn)),
	"api-tokens-create":     sessionOnly(perm(authz.APITokensManageOwn)),
	"api-tokens-rename":     sessionOnly(perm(authz.APITokensManageOwn)),
	"api-tokens-revoke":     sessionOnly(perm(authz.APITokensManageOwn)),
	"api-tokens-revoke-all": sessionOnly(perm(authz.APITokensManageOwn)),

	// ----- api_tokens.manage.any (session only, see header) -----
	"users-tokens-list":       sessionOnly(perm(authz.APITokensManageAny)),
	"users-tokens-revoke":     sessionOnly(perm(authz.APITokensManageAny)),
	"users-tokens-revoke-all": sessionOnly(perm(authz.APITokensManageAny)),

	// ----- library.read (shared library state, not private) -----
	"libraries-list":       perm(authz.LibraryRead),
	"libraries-get":        perm(authz.LibraryRead),
	"library-list":         perm(authz.LibraryRead),
	"media-search":         perm(authz.LibraryRead),
	"media-get-movie":      perm(authz.LibraryRead),
	"media-get-series":     perm(authz.LibraryRead),
	"media-get-person":     perm(authz.LibraryRead),
	"title-status-get":     perm(authz.LibraryRead),
	"feed-get":             perm(authz.LibraryRead),
	"files-match-decision": perm(authz.LibraryRead),
	"tracking-list":        perm(authz.LibraryRead),
	"tracking-get":         perm(authz.LibraryRead),
	"tracking-wants":       perm(authz.LibraryRead),
	"tracking-by-tmdb":     perm(authz.LibraryRead),

	// ----- library.write -----
	"libraries-create":  perm(authz.LibraryWrite),
	"libraries-update":  perm(authz.LibraryWrite),
	"libraries-delete":  perm(authz.LibraryWrite),
	"filesystem-browse": perm(authz.LibraryWrite),

	// ----- library.scan -----
	"libraries-scan": perm(authz.LibraryScan),

	// ----- media.write -----
	"files-match":   perm(authz.MediaWrite),
	"files-unmatch": perm(authz.MediaWrite),
	"files-detach":  perm(authz.MediaWrite),

	// ----- hygiene.read -----
	"unmatched-files-list": perm(authz.HygieneRead),
	"unmatched-files-get":  perm(authz.HygieneRead),

	// ----- jobs.read -----
	"download-jobs-list":              perm(authz.JobsRead),
	"download-jobs-get":               perm(authz.JobsRead),
	"download-jobs-timeline":          perm(authz.JobsRead),
	"download-jobs-list-import-tasks": perm(authz.JobsRead),
	"download-jobs-history":           perm(authz.JobsRead),
	"download-jobs-list-for-movie":    perm(authz.JobsRead),
	"download-jobs-list-for-series":   perm(authz.JobsRead),
	"import-tasks-list":               perm(authz.JobsRead),
	"import-tasks-counts":             perm(authz.JobsRead),
	"import-tasks-get":                perm(authz.JobsRead),
	"import-tasks-timeline":           perm(authz.JobsRead),
	"import-tasks-history":            perm(authz.JobsRead),
	"search-history-get":              perm(authz.JobsRead),
	"search-runs-get":                 perm(authz.JobsRead),

	// ----- jobs.manage (incl. acquisition-operator surface, see header) -----
	"download-jobs-reimport":              perm(authz.JobsManage),
	"download-jobs-retry":                 perm(authz.JobsManage),
	"download-jobs-cancel":                perm(authz.JobsManage),
	"import-tasks-reimport":               perm(authz.JobsManage),
	"import-tasks-cancel":                 perm(authz.JobsManage),
	"download-candidates-list-movie":      perm(authz.JobsManage),
	"download-candidates-list-series":     perm(authz.JobsManage),
	"download-candidates-preview-movie":   perm(authz.JobsManage),
	"download-candidates-preview-series":  perm(authz.JobsManage),
	"download-candidates-download-movie":  perm(authz.JobsManage),
	"download-candidates-download-series": perm(authz.JobsManage),
	"tracking-proposals":                  perm(authz.JobsManage),
	"proposals-approve":                   perm(authz.JobsManage),
	"proposals-decline":                   perm(authz.JobsManage),
	"tracking-set-autonomy":               perm(authz.JobsManage),
	"tracking-retry":                      perm(authz.JobsManage),
	"wants-cancel":                        perm(authz.JobsManage),
	"wants-search-now":                    perm(authz.JobsManage),

	// ----- admin.settings.read -----
	"settings-list":      perm(authz.AdminSettingsRead),
	"email-provider-get": perm(authz.AdminSettingsRead),

	// ----- admin.settings.write -----
	// The email tests send mail, and -test-config connects to an unsaved host.
	"settings-patch":             perm(authz.AdminSettingsWrite),
	"email-provider-save":        perm(authz.AdminSettingsWrite),
	"email-provider-test":        perm(authz.AdminSettingsWrite),
	"email-provider-test-config": perm(authz.AdminSettingsWrite),

	// ----- admin.rules.read -----
	// quality-test-profile and routing-evaluate are dry runs: they evaluate the
	// saved rules and return, writing nothing and calling nothing outside
	// Arrflix.
	"quality-list-profiles":       perm(authz.AdminRulesRead),
	"quality-get-profile":         perm(authz.AdminRulesRead),
	"quality-list-custom-formats": perm(authz.AdminRulesRead),
	"quality-get-custom-format":   perm(authz.AdminRulesRead),
	"quality-list-tiers":          perm(authz.AdminRulesRead),
	"quality-list-bins":           perm(authz.AdminRulesRead),
	"quality-list-size-defaults":  perm(authz.AdminRulesRead),
	"quality-test-profile":        perm(authz.AdminRulesRead),
	"routing-list-rules":          perm(authz.AdminRulesRead),
	"routing-get-rule":            perm(authz.AdminRulesRead),
	"routing-get-fields":          perm(authz.AdminRulesRead),
	"routing-evaluate":            perm(authz.AdminRulesRead),
	"name-templates-list":         perm(authz.AdminRulesRead),
	"name-templates-get":          perm(authz.AdminRulesRead),
	"name-templates-get-default":  perm(authz.AdminRulesRead),

	// ----- admin.rules.write -----
	"quality-create-profile":       perm(authz.AdminRulesWrite),
	"quality-update-profile":       perm(authz.AdminRulesWrite),
	"quality-delete-profile":       perm(authz.AdminRulesWrite),
	"quality-create-custom-format": perm(authz.AdminRulesWrite),
	"quality-update-custom-format": perm(authz.AdminRulesWrite),
	"quality-delete-custom-format": perm(authz.AdminRulesWrite),
	"quality-bind-tier":            perm(authz.AdminRulesWrite),
	"routing-create-rule":          perm(authz.AdminRulesWrite),
	"routing-update-rule":          perm(authz.AdminRulesWrite),
	"routing-delete-rule":          perm(authz.AdminRulesWrite),
	"routing-reorder-rules":        perm(authz.AdminRulesWrite),
	"name-templates-create":        perm(authz.AdminRulesWrite),
	"name-templates-update":        perm(authz.AdminRulesWrite),
	"activity-undo-batch":          perm(authz.AdminRulesWrite),
	"name-templates-delete":        perm(authz.AdminRulesWrite),

	// ----- admin.indexers.read -----
	// These reads expose no secret. Prowlarr masks only the fields it marks
	// private; IndexerService masks the secrets it returns in clear (every
	// Cardigann secret setting, unmarked secrets of built-in indexers, the
	// Torrent RSS feed URL).
	"indexers-list-configured": perm(authz.AdminIndexersRead),
	"indexers-get":             perm(authz.AdminIndexersRead),
	"indexers-get-schema":      perm(authz.AdminIndexersRead),

	// ----- admin.indexers.manage -----
	// Tests reach the indexer sites and can put an indexer into Prowlarr's
	// back-off; indexers-action is an opaque Prowlarr pass-through.
	"indexers-save":         perm(authz.AdminIndexersManage),
	"indexers-delete":       perm(authz.AdminIndexersManage),
	"indexers-toggle":       perm(authz.AdminIndexersManage),
	"indexers-action":       perm(authz.AdminIndexersManage),
	"indexers-test-all":     perm(authz.AdminIndexersManage),
	"indexers-test-saved":   perm(authz.AdminIndexersManage),
	"indexers-test-unsaved": perm(authz.AdminIndexersManage),

	// ----- admin.downloaders.read -----
	// downloaders-path-checks checks the saved downloaders' mappings and
	// persists nothing.
	"downloaders-list":        perm(authz.AdminDownloadersRead),
	"downloaders-get":         perm(authz.AdminDownloadersRead),
	"downloaders-get-default": perm(authz.AdminDownloadersRead),
	"downloaders-path-checks": perm(authz.AdminDownloadersRead),

	// ----- admin.downloaders.manage -----
	// Anything taking a draft configuration (-test-config, the POST
	// -path-check) can point Arrflix at an arbitrary host or folder, so it is
	// not a read.
	"downloaders-create":      perm(authz.AdminDownloadersManage),
	"downloaders-update":      perm(authz.AdminDownloadersManage),
	"downloaders-delete":      perm(authz.AdminDownloadersManage),
	"downloaders-test":        perm(authz.AdminDownloadersManage),
	"downloaders-test-config": perm(authz.AdminDownloadersManage),
	"downloaders-path-check":  perm(authz.AdminDownloadersManage),

	// ----- requests.view.any (see header) -----
	"tracking-requesters": perm(authz.RequestViewAny),

	// ----- AnyOf floor + service refinement -----
	// requests read = own/any: the gate passes a holder of either key; the
	// service filters (List) or checks ownership (Get).
	"requests-list": anyOf(authz.RequestViewOwn, authz.RequestViewAny),
	"requests-get":  anyOf(authz.RequestViewOwn, authz.RequestViewAny),
	// requests-create floor: holding ANY create key clears the gate; the service
	// enforces the exact requests.create:<type>:<tier> from the parsed body,
	// which the middleware can't see (it runs before body parse).
	"requests-create": anyOf(
		authz.RequestCreate(model.MediaTypeMovie, "HD"),
		authz.RequestCreate(model.MediaTypeMovie, "4K"),
		authz.RequestCreate(model.MediaTypeSeries, "HD"),
		authz.RequestCreate(model.MediaTypeSeries, "4K"),
	),
	// requests-approve/deny floor: holding the key for EITHER media type clears
	// the gate; the service refines to the exact approve/deny:<type> once the
	// pending row (and its type) is loaded.
	"requests-approve": anyOf(
		authz.RequestApprove(model.MediaTypeMovie),
		authz.RequestApprove(model.MediaTypeSeries),
	),
	"requests-deny": anyOf(
		authz.RequestDeny(model.MediaTypeMovie),
		authz.RequestDeny(model.MediaTypeSeries),
	),
	// requests-cancel = own/any: the service computes ownership from the request's
	// requested_by.
	"requests-cancel": anyOf(authz.RequestCancelOwn, authz.RequestCancelAny),
	// tracking-cancel = own/any: the service computes ownership from the
	// tracking's requester set.
	"tracking-cancel": anyOf(authz.TrackingCancelOwn, authz.TrackingCancelAny),
}
