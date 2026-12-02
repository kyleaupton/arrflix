package pathmapping

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/kyleaupton/arrflix/internal/model"
)

// Download is one finished download as the downloader reports it. Path is in
// the downloader's frame; Size is 0 when the downloader reports none.
type Download struct {
	Name string
	Path string
	Size int64
}

// SaveFolder is the downloader's save folder, in its own frame, and the free
// space it reports for that folder's disk (nil when it reports none).
type SaveFolder struct {
	Path      string
	FreeBytes *int64
}

// FS is what Check reads from Arrflix's filesystem. Tests substitute their
// own; OS reads the real one.
type FS struct {
	Stat      func(path string) (os.FileInfo, error)
	Device    DeviceFunc
	FreeBytes func(path string) (int64, error)
}

// DeviceFunc returns the device a path lives on.
type DeviceFunc func(path string) (uint64, error)

// OS is the real filesystem.
func OS() FS {
	return FS{Stat: os.Stat, Device: Device, FreeBytes: FreeBytes}
}

// CheckInput is everything Check needs about one downloader.
type CheckInput struct {
	Mappings []model.PathMapping
	// Owned are finished downloads Arrflix sent to the downloader, newest
	// first. Arrflix will import these, so any it can't find fails the check.
	Owned []Download
	// Others are the downloader's other finished downloads, newest first.
	// They may legitimately live where Arrflix can't see, so they only count
	// as evidence when found.
	Others []Download
	// SaveFolder is asked for only when no download was found. It reports
	// false when the downloader didn't say where it saves, which makes the
	// check unavailable.
	SaveFolder func() (SaveFolder, bool)
	Libraries  []model.Library
}

const (
	// maxFound is how many found downloads the evidence lists.
	maxFound = 3
	// maxOthers bounds how many of the downloader's other downloads are
	// looked for.
	maxOthers = 20
)

// Check answers whether Arrflix can see the downloader's downloads, using the
// strongest evidence there is: finished downloads first, then the save folder
// and the free space on its disk. It never returns an error; a check that
// can't run says so in its status.
func Check(in CheckInput, fs FS) model.PathCheck {
	r := New(in.Mappings)
	out := model.PathCheck{
		Found:     []model.PathCheckDownload{},
		Mappings:  checkMappings(in.Mappings, fs),
		Libraries: []model.PathCheckLibrary{},
	}

	var folder string // where found downloads live, for the hardlink verdicts
	for _, d := range in.Owned {
		got, dir, ok := locate(r, d, fs)
		if !ok {
			out.Status = model.PathCheckNotVisible
			out.Missing = &got
			return out
		}
		if len(out.Found) < maxFound {
			out.Found = append(out.Found, got)
		}
		if folder == "" {
			folder = dir
		}
	}
	if len(out.Found) == 0 {
		for i, d := range in.Others {
			if i >= maxOthers || len(out.Found) == maxFound {
				break
			}
			if got, dir, ok := locate(r, d, fs); ok {
				out.Found = append(out.Found, got)
				if folder == "" {
					folder = dir
				}
			}
		}
	}
	if len(out.Found) > 0 {
		out.Status = model.PathCheckConfirmed
		out.Libraries = verdicts(folder, in.Libraries, fs.Device)
		return out
	}

	sf, ok := in.SaveFolder()
	if !ok {
		out.Status = model.PathCheckUnavailable
		out.Message = "the downloader didn't report where it saves"
		return out
	}
	res, err := r.ToCanonical(sf.Path)
	if err != nil {
		out.Status = model.PathCheckUnavailable
		out.Message = fmt.Sprintf("the downloader reported a save folder Arrflix can't resolve: %q", sf.Path)
		return out
	}
	f := model.PathCheckFolder{DownloaderPath: sf.Path, ArrflixPath: res.Path, DownloaderFreeBytes: sf.FreeBytes}
	if info, err := fs.Stat(res.Path); err == nil && info.IsDir() {
		f.Exists = true
	}
	out.SaveFolder = &f
	if !f.Exists {
		out.Status = model.PathCheckNotVisible
		return out
	}
	if free, err := fs.FreeBytes(res.Path); err == nil {
		f.ArrflixFreeBytes = &free
		if sf.FreeBytes != nil {
			same := sameDisk(*sf.FreeBytes, free)
			f.SameDisk = &same
		}
	}
	if f.SameDisk != nil && !*f.SameDisk {
		out.Status = model.PathCheckNotVisible
		return out
	}
	out.Status = model.PathCheckLikely
	out.Libraries = verdicts(res.Path, in.Libraries, fs.Device)
	return out
}

// locate looks for d on Arrflix's side. It reports the evidence row, the
// folder d lives in, and whether it was found with the size the downloader
// reports. Size is only compared for a single file; a folder's size can
// include files the downloader skipped.
func locate(r *Resolver, d Download, fs FS) (model.PathCheckDownload, string, bool) {
	row := model.PathCheckDownload{Name: d.Name, DownloaderPath: d.Path, Size: d.Size}
	res, err := r.ToCanonical(d.Path)
	if err != nil {
		row.Problem = "missing"
		return row, "", false
	}
	row.ArrflixPath = res.Path
	info, err := fs.Stat(res.Path)
	if err != nil {
		row.Problem = "missing"
		return row, "", false
	}
	if info.IsDir() {
		return row, res.Path, true
	}
	if d.Size > 0 && info.Size() != d.Size {
		row.Problem = "size_mismatch"
		row.ArrflixSize = info.Size()
		return row, "", false
	}
	return row, filepath.Dir(res.Path), true
}

// sameDisk reports whether two free-space readings of what should be one disk
// agree. They're taken moments apart while downloads may be writing, so they
// may differ by up to 1 GiB or 1%, whichever is larger.
func sameDisk(a, b int64) bool {
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	tolerance := max(int64(1)<<30, max(a, b)/100)
	return diff <= tolerance
}

func checkMappings(mappings []model.PathMapping, fs FS) []model.PathCheckMapping {
	out := make([]model.PathCheckMapping, 0, len(mappings))
	for _, m := range mappings {
		row := model.PathCheckMapping{DownloaderPath: m.DownloaderPath, ArrflixPath: m.ArrflixPath}
		if info, err := fs.Stat(m.ArrflixPath); err == nil && info.IsDir() {
			row.ArrflixPathExists = true
		}
		out = append(out, row)
	}
	return out
}

// LinkVerdict is whether a file in one folder can be hardlinked into another.
type LinkVerdict string

const (
	// LinkHardlink: both folders are on one device, so imports hardlink.
	LinkHardlink LinkVerdict = "hardlink"
	// LinkCopy: the folders are on different devices, so imports copy.
	LinkCopy LinkVerdict = "copy"
	// LinkUnknown: a device couldn't be read, usually because the library
	// root doesn't exist.
	LinkUnknown LinkVerdict = "unknown"
)

// Verdict compares the devices of path and libraryRoot. The error explains
// LinkUnknown and is nil otherwise.
func Verdict(path, libraryRoot string, device DeviceFunc) (LinkVerdict, error) {
	a, err := device(path)
	if err != nil {
		return LinkUnknown, err
	}
	b, err := device(libraryRoot)
	if err != nil {
		return LinkUnknown, err
	}
	if a == b {
		return LinkHardlink, nil
	}
	return LinkCopy, nil
}

func verdicts(folder string, libraries []model.Library, device DeviceFunc) []model.PathCheckLibrary {
	out := make([]model.PathCheckLibrary, 0, len(libraries))
	for _, lib := range libraries {
		verdict, err := Verdict(folder, lib.RootPath, device)
		row := model.PathCheckLibrary{
			LibraryID:   lib.ID,
			LibraryName: lib.Name,
			RootPath:    lib.RootPath,
			Verdict:     string(verdict),
		}
		if err != nil {
			row.Message = err.Error()
		}
		out = append(out, row)
	}
	return out
}
