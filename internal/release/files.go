package release

import (
	"path"
	"strings"
)

// Kinds of file found in a download, by lower-case extension.
var (
	VideoExt   = map[string]bool{".mkv": true, ".mp4": true, ".m4v": true, ".avi": true, ".mov": true, ".wmv": true, ".ts": true, ".m2ts": true, ".webm": true, ".mpg": true, ".mpeg": true, ".flv": true, ".divx": true, ".ogm": true}
	ArchiveExt = map[string]bool{".rar": true, ".zip": true, ".7z": true, ".r00": true, ".001": true}
	// ProgramExt holds things no video release has any business containing.
	ProgramExt = map[string]bool{".exe": true, ".scr": true, ".bat": true, ".cmd": true, ".com": true, ".lnk": true, ".msi": true, ".vbs": true, ".ps1": true, ".js": true, ".jar": true, ".apk": true, ".dmg": true}
)

// bigProgram is the size from which a program is the point of a download
// rather than litter left in it. Real releases sometimes carry a tiny one.
const bigProgram = 50 << 20

// FileInfo is one file of a download.
type FileInfo struct {
	Name string
	Size int64
}

// BigProgram says whether a file is a program large enough to be the point of
// a download, which makes the download a fake whatever else is in it.
func BigProgram(name string, size int64) bool {
	return size >= bigProgram && ProgramExt[strings.ToLower(path.Ext(name))]
}

// FakeProgram looks through a download's file list, before any of it has to
// arrive, and names the program that gives it away as a fake. It returns ""
// when nothing is plainly wrong.
func FakeProgram(files []FileInfo) string {
	program, playable := "", false
	for _, f := range files {
		name := path.Base(strings.ReplaceAll(f.Name, `\`, "/"))
		ext := strings.ToLower(path.Ext(name))
		switch {
		case ProgramExt[ext]:
			if BigProgram(name, f.Size) {
				return name
			}
			if program == "" {
				program = name
			}
		case VideoExt[ext], ArchiveExt[ext]:
			playable = true
		}
	}
	if playable {
		return ""
	}
	return program
}
