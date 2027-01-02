package forgejwt

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

// Next-floor residue for the forgejwt package (crux#595): fileGID's
// non-Stat_t arm. A FileInfo whose Sys() is not the platform's Stat_t (an
// in-memory file system, or a nil Sys) reports no group rather than
// panicking or inventing one.

func TestFileGIDReportsNothingForAForeignFileInfo(t *testing.T) {
	mapfs := fstest.MapFS{"k": &fstest.MapFile{Data: []byte("x")}}
	info, err := fs.Stat(mapfs, "k")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := fileGID(info); ok {
		t.Fatal("an in-memory FileInfo has no owning group, want ok=false")
	}
	if _, ok := fileGID(nilSysFileInfo{}); ok {
		t.Fatal("a nil Sys() has no owning group, want ok=false")
	}
}

// nilSysFileInfo is an fs.FileInfo whose Sys() is nil.
type nilSysFileInfo struct {
	fs.FileInfo
}

func (nilSysFileInfo) Sys() any { return nil }
