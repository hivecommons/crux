package substratebridge

// Own-suite calls and error paths for the functions the per-function
// coverage gate left below its floor (crux#595, residue recorded by
// crux#594's first run).

import (
	"crypto/rand"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

var errDiskFull = errors.New("no space left on device")

// specialKind names every mode Pack leaves out; the round-trip tests only
// ever produced a fifo and a socket.
func TestSpecialKindNamesEverySkippedMode(t *testing.T) {
	for _, tc := range []struct {
		mode os.FileMode
		want string
	}{
		{os.ModeSocket, "socket"},
		{os.ModeNamedPipe, "fifo"},
		{os.ModeDevice, "device"},
		{0, "special file"},
	} {
		if got := specialKind(tc.mode); got != tc.want {
			t.Errorf("specialKind(%v) = %q, want %q", tc.mode, got, tc.want)
		}
	}
}

// zeroReader pads a file that was truncated under the packer so the archive
// stays well formed.
func TestZeroReaderPadsWithZeros(t *testing.T) {
	p := make([]byte, 8)
	n, err := (zeroReader{}).Read(p)
	if n != len(p) || err != nil {
		t.Fatalf("Read = %d, %v; want %d, nil", n, err, len(p))
	}
	for _, b := range p {
		if b != 0 {
			t.Fatalf("Read wrote %d, want a zero pad", b)
		}
	}
}

// Unwrap is what lets http.ResponseController reach the run stream's
// Flusher through the recorder.
func TestStatusRecorderUnwrap(t *testing.T) {
	rec := httptest.NewRecorder()
	w := statusRecorder{ResponseWriter: rec}
	if w.Unwrap() != rec {
		t.Fatal("Unwrap returned a different writer than the one recorded")
	}
}

// A failing writer is the disk under a workspace transfer filling up. Where
// the failure surfaces depends on where the stream stands when it hits:
// failWriter fails every write, so the first one — the gzip header the
// first tar header write triggers — fails in WriteHeader; an empty tree
// writes nothing until tar's closing blocks, so the same failure surfaces
// at the tar close; budgetWriter accepts the stream until its budget is
// spent, so a file large enough to compress past the budget fails mid-copy.
func TestPackSkippedReportsWriterFailures(t *testing.T) {
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "keep.txt"), "kept")
	if _, err := PackSkipped(src, &failWriter{}); err == nil {
		t.Error("PackSkipped accepted a writer that fails at the first header")
	}
	empty := t.TempDir()
	if _, err := PackSkipped(empty, &failWriter{}); err == nil {
		t.Error("PackSkipped accepted a writer that fails at the tar close")
	}
	big := make([]byte, 1<<20)
	if _, err := rand.Read(big); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "big.bin"), string(big))
	if _, err := PackSkipped(src, &budgetWriter{budget: 64 << 10}); err == nil {
		t.Error("PackSkipped accepted a writer that fails mid-copy")
	}
}

type failWriter struct{}

func (failWriter) Write(p []byte) (int, error) {
	return 0, errDiskFull
}

type budgetWriter struct {
	budget, written int
}

func (w *budgetWriter) Write(p []byte) (int, error) {
	w.written += len(p)
	if w.written > w.budget {
		return 0, errDiskFull
	}
	return len(p), nil
}
