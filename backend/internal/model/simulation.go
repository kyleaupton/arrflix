package model

// MissingInput names a Subject field a simulation's caller didn't give and
// that a check or condition asked for, so its verdict didn't take it into
// account. Label is the field's display label.
type MissingInput struct {
	Path  string `json:"path" doc:"Field path, e.g. candidate.seeders"`
	Label string `json:"label" doc:"Field display label, e.g. Seeders"`
}
