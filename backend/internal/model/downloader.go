package model

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Downloader is the domain shape for a downloader row.
//
// Password is held for building the downloader client and is never
// serialized: the API is write-only for it and reports hasPassword instead.
type Downloader struct {
	ID         uuid.UUID       `json:"id"`
	Name       string          `json:"name"`
	Type       string          `json:"type"`
	Protocol   string          `json:"protocol"`
	URL        string          `json:"url"`
	Username   *string         `json:"username"`
	Password   *string         `json:"-"`
	ConfigJSON json.RawMessage `json:"configJson" swaggertype:"object"`
	Enabled    bool            `json:"enabled"`
	Default    bool            `json:"default"`
	// PathMappings translate the paths this downloader reports into
	// Arrflix's; empty when both see storage at the same paths.
	PathMappings []PathMapping `json:"pathMappings"`
	CreatedAt    time.Time     `json:"createdAt"`
	UpdatedAt    time.Time     `json:"updatedAt"`
}

// DownloaderWithStatus is the list-endpoint shape: Downloader embedded
// alongside whether a password is stored, a runtime Initialized flag
// indicating whether the manager currently has an initialized client for this
// downloader, and why its last login failed while it has none.
type DownloaderWithStatus struct {
	Downloader
	HasPassword     bool   `json:"hasPassword" doc:"Whether a password is stored; the password itself is never returned"`
	Initialized     bool   `json:"initialized"`
	ConnectionError string `json:"connectionError,omitempty" doc:"Why Arrflix's last login to the downloader failed, worded for the operator; absent while it is connected or no login has failed"`
}
