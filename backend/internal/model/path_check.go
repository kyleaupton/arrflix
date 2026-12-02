package model

import "github.com/google/uuid"

// PathMapping tells Arrflix where one of a downloader's folders appears on
// Arrflix's side: a path the downloader reports under DownloaderPath is read
// under ArrflixPath instead. Both are absolute.
type PathMapping struct {
	DownloaderPath string `json:"downloaderPath"`
	ArrflixPath    string `json:"arrflixPath"`
}

// PathCheckStatus is how sure Arrflix is that it can see a downloader's
// downloads.
type PathCheckStatus string

const (
	// PathCheckConfirmed: finished downloads were found on Arrflix's side.
	PathCheckConfirmed PathCheckStatus = "confirmed"
	// PathCheckLikely: there were no finished downloads to look for, but the
	// downloader's save folder exists on Arrflix's side, on what looks like
	// the same disk. SaveFolder holds the evidence.
	PathCheckLikely PathCheckStatus = "likely"
	// PathCheckNotVisible: a download, or the save folder, isn't where the
	// mappings say it should be, so imports from this downloader will fail.
	PathCheckNotVisible PathCheckStatus = "not_visible"
	// PathCheckUnavailable: the check couldn't run. Message says why.
	PathCheckUnavailable PathCheckStatus = "unavailable"
)

// PathCheck is the answer to "can Arrflix see this downloader's downloads?",
// with the evidence behind it.
type PathCheck struct {
	Status PathCheckStatus `json:"status" enum:"confirmed,likely,not_visible,unavailable"`
	// Message explains an unavailable check.
	Message string `json:"message,omitempty"`
	// Found holds up to three downloads located on Arrflix's side.
	Found []PathCheckDownload `json:"found"`
	// Missing is the download Arrflix couldn't find, when that is why the
	// status is not_visible.
	Missing *PathCheckDownload `json:"missing,omitempty"`
	// SaveFolder is the downloader's save folder, checked when there were no
	// finished downloads to look for.
	SaveFolder *PathCheckFolder `json:"saveFolder,omitempty"`
	// Mappings reports, per mapping, whether its Arrflix path exists.
	Mappings []PathCheckMapping `json:"mappings"`
	// Libraries holds whether imports into each library hardlink or copy. It
	// is empty unless the status is confirmed or likely.
	Libraries []PathCheckLibrary `json:"libraries"`
}

// PathCheckDownload is one finished download, where the downloader says it
// is and where Arrflix looked.
type PathCheckDownload struct {
	Name           string `json:"name"`
	DownloaderPath string `json:"downloaderPath"`
	ArrflixPath    string `json:"arrflixPath"`
	// Size is the size the downloader reports; 0 when it reports none.
	Size int64 `json:"size"`
	// Problem is why a missing download didn't count as found; empty when
	// it was found.
	Problem string `json:"problem,omitempty" enum:"missing,size_mismatch"`
	// ArrflixSize is the size Arrflix found, for a size_mismatch.
	ArrflixSize int64 `json:"arrflixSize,omitempty"`
}

// PathCheckFolder is the downloader's save folder as each side sees it.
type PathCheckFolder struct {
	DownloaderPath string `json:"downloaderPath"`
	ArrflixPath    string `json:"arrflixPath"`
	Exists         bool   `json:"exists"`
	// The free space each side reports for the folder's disk, when known.
	DownloaderFreeBytes *int64 `json:"downloaderFreeBytes,omitempty"`
	ArrflixFreeBytes    *int64 `json:"arrflixFreeBytes,omitempty"`
	// SameDisk is whether the two free-space figures agree; nil when they
	// couldn't be compared.
	SameDisk *bool `json:"sameDisk,omitempty"`
}

// PathCheckMapping is one mapping and whether its Arrflix path is a folder
// Arrflix can see.
type PathCheckMapping struct {
	DownloaderPath    string `json:"downloaderPath"`
	ArrflixPath       string `json:"arrflixPath"`
	ArrflixPathExists bool   `json:"arrflixPathExists"`
}

// PathCheckLibrary is whether imports from the downloader's folder into one
// library hardlink or copy.
type PathCheckLibrary struct {
	LibraryID   uuid.UUID `json:"libraryId"`
	LibraryName string    `json:"libraryName"`
	RootPath    string    `json:"rootPath"`
	Verdict     string    `json:"verdict" enum:"hardlink,copy,unknown"`
	// Message explains an unknown verdict.
	Message string `json:"message,omitempty"`
}

// DownloaderPathCheck is one saved downloader's path check.
type DownloaderPathCheck struct {
	DownloaderID uuid.UUID `json:"downloaderId"`
	Check        PathCheck `json:"check"`
}
