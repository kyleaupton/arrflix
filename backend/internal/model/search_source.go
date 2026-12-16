package model

// SearchSource is which flow ran an indexer search: the automatic search of a
// want, or the interactive candidate search.
type SearchSource string

const (
	SearchSourceAcquisition SearchSource = "acquisition"
	SearchSourceInteractive SearchSource = "interactive"
)
