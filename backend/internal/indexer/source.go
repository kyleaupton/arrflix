package indexer

import "context"

// IndexerSource abstracts indexer search operations.
// Implementations handle protocol-specific quirks and validate results at the boundary.
type IndexerSource interface {
	// Search asks each enabled indexer for the query and returns the merged,
	// validated results plus one outcome per enabled indexer. Invalid results
	// (e.g., missing download URL) are filtered out.
	//
	// It returns a retryable BadGateway error when no indexer answered (every
	// one failed or was unavailable, none is enabled, or the backend is
	// unreachable). Outcomes are filled in even then, so a failed search can
	// still be recorded. A partial failure is not an error.
	Search(ctx context.Context, query SearchQuery) (SearchResponse, error)

	// ListIndexers returns information about all configured indexers.
	ListIndexers(ctx context.Context) ([]IndexerInfo, error)

	// Test verifies connectivity to the indexer backend.
	Test(ctx context.Context) error
}
