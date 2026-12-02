// Package pathmapping translates paths between a downloader's view of storage
// and Arrflix's, and checks that the translation finds real downloads. It is
// pure: callers hand it a downloader's mappings and what the downloader
// reported, and it never reads persistence.
//
// A path no mapping matches is used unchanged, so an install where the
// downloader and Arrflix mount storage at the same paths needs no mappings.
package pathmapping

import (
	"path/filepath"
	"strings"

	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
)

// Resolver maps paths through one downloader's mappings.
type Resolver struct {
	mappings []model.PathMapping
}

// New returns a Resolver over one downloader's mappings.
func New(mappings []model.PathMapping) *Resolver {
	return &Resolver{mappings: mappings}
}

// Resolution is a path translated into the other side's frame. Mapping is the
// mapping that applied, nil when none matched and Path is the input, cleaned.
type Resolution struct {
	Path    string
	Mapping *model.PathMapping
}

// ToCanonical maps path, as the downloader reports it, into Arrflix's frame.
// The mapping with the longest downloader path that contains path on whole
// path segments wins, so nested mappings resolve to the innermost one. A
// relative path is an error: it is never resolved against the working
// directory.
func (r *Resolver) ToCanonical(path string) (Resolution, error) {
	return r.translate(path, func(m model.PathMapping) (string, string) { return m.DownloaderPath, m.ArrflixPath })
}

// FromCanonical maps arrflixPath into the downloader's frame, the reverse of
// ToCanonical: the mapping with the longest Arrflix path that contains it
// wins.
func (r *Resolver) FromCanonical(arrflixPath string) (Resolution, error) {
	return r.translate(arrflixPath, func(m model.PathMapping) (string, string) { return m.ArrflixPath, m.DownloaderPath })
}

// translate rewrites path's longest matching prefix, where sides picks the
// (from, to) prefixes of a mapping.
func (r *Resolver) translate(path string, sides func(model.PathMapping) (string, string)) (Resolution, error) {
	clean, err := cleanAbs(path)
	if err != nil {
		return Resolution{}, err
	}
	best := -1
	var out Resolution
	for i := range r.mappings {
		from, to := sides(r.mappings[i])
		from = filepath.Clean(from)
		rel, ok := under(from, clean)
		if ok && len(from) > best {
			best = len(from)
			out = Resolution{Path: filepath.Join(filepath.Clean(to), rel), Mapping: &r.mappings[i]}
		}
	}
	if out.Mapping == nil {
		return Resolution{Path: clean}, nil
	}
	return out, nil
}

// cleanAbs cleans path and rejects a relative one.
func cleanAbs(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", apperrors.Internalf("path %q is relative; only absolute paths can be resolved", path).
			Op("pathmapping.cleanAbs").
			NotRetryable()
	}
	return filepath.Clean(path), nil
}

// under reports whether path is base or lies beneath it on whole segments
// ("/data" contains "/data/x" but not "/database"), and returns the remainder.
// Both arguments must be clean and absolute.
func under(base, path string) (string, bool) {
	if path == base {
		return "", true
	}
	prefix := base
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	rest, ok := strings.CutPrefix(path, prefix)
	return rest, ok
}
