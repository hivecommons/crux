package audit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	dirMode  = 0o700
	fileMode = 0o600
)

func ensureParent(path string) error {
	dir := filepath.Dir(path)
	if dir == "." || dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return fmt.Errorf("audit: create directory: %w", err)
	}
	return nil
}

func openAppend(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, fileMode) // #nosec G304 -- path is this process's own audit journal at the configured path; append-only open
	if err != nil {
		return nil, fmt.Errorf("audit: open journal: %w", err)
	}
	return f, nil
}

// readJournal reads the whole journal; a missing file is an empty one.
func readJournal(path string) ([]byte, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- path is this process's own audit journal; the content is only decoded as chained records
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("audit: read journal: %w", err)
	}
	return data, nil
}

// loadJournal reads the journal and repairs a torn tail, so the bytes it
// returns always end at a record boundary: a crash or a full disk during an
// earlier append cannot disable every later read.
func loadJournal(path string) ([]byte, error) {
	data, err := readJournal(path)
	if err != nil {
		return nil, err
	}
	return repairTornTail(path, data)
}

// repairTornTail makes a crash or a full disk in the middle of one append
// harmless: a journal whose last byte is not a newline holds either a torn
// write (truncate it, since it was never acknowledged) or a complete record
// whose newline was lost (keep the record and restore the separator). A
// malformed line anywhere before the last is real damage and is left for the
// reader to report. This is the same recovery the other append-only journals
// give themselves (crux#568 fixed the command log; crux#761 is the audit
// half).
func repairTornTail(path string, data []byte) ([]byte, error) {
	if len(data) == 0 || data[len(data)-1] == '\n' {
		return data, nil
	}
	cut := bytes.LastIndexByte(data, '\n') + 1
	if _, _, err := decodeObject(bytes.TrimSpace(data[cut:])); err != nil {
		// A torn write: the record was never acknowledged, so drop it.
		if err := os.Truncate(path, int64(cut)); err != nil {
			return nil, fmt.Errorf("audit: repair torn journal tail: %w", err)
		}
		return data[:cut], nil
	}
	// A complete record whose separator was lost: keep it, and restore the
	// separator so the next append cannot graft onto this line.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, fileMode) // #nosec G304 -- append-only open of this process's own audit journal to restore a lost separator
	if err != nil {
		return nil, fmt.Errorf("audit: restore separator: %w", err)
	}
	defer f.Close()
	if _, err := f.Write([]byte("\n")); err != nil {
		return nil, fmt.Errorf("audit: restore separator: %w", err)
	}
	if err := f.Sync(); err != nil {
		return nil, fmt.Errorf("audit: sync journal: %w", err)
	}
	return data, nil
}

// endsWithNewline reports whether path is absent, empty or ends with a
// newline — a journal with nothing for repairTornTail to do. It reads only
// the file's last byte, so checking before every append does not turn into a
// full read of the journal.
func endsWithNewline(path string) (bool, error) {
	f, err := os.Open(path) // #nosec G304 -- path is this process's own audit journal; only its last byte is checked
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("audit: open journal: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, fmt.Errorf("audit: stat journal: %w", err)
	}
	if st.Size() == 0 {
		return true, nil
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], st.Size()-1); err != nil {
		return false, fmt.Errorf("audit: read journal tail: %w", err)
	}
	return last[0] == '\n', nil
}

// readRecords decodes every non-blank line in path. A missing file is empty.
// A torn final line is repaired first, since it was never acknowledged.
func readRecords(path string) ([]Record, error) {
	data, err := loadJournal(path)
	if err != nil {
		return nil, err
	}
	var out []Record
	err = readLines(bytes.NewReader(data), func(line []byte, _ bool) error {
		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			return fmt.Errorf("audit: decode journal line: %w", err)
		}
		out = append(out, rec)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// tailChunk is the first read size tailLine takes from the end of a journal;
// each further read doubles it, so a long newest line costs O(its length).
const tailChunk = 4096

// lastLine returns the newest non-blank line of path, trimmed as readLines
// trims it, reading backwards from the end so the cost does not grow with the
// journal (#762). A missing file, or one with no non-blank line, yields nil.
func lastLine(path string) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- path is this process's own audit journal; only the newest record is decoded
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("audit: open journal: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("audit: stat journal: %w", err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("audit: journal %s is a directory", path)
	}
	return tailLine(f, info.Size())
}

// tailLine returns the last non-blank '\n'-separated line of the size bytes
// r holds, trimmed of surrounding whitespace. It reads only the end of r:
// enough to hold that line and whatever blank lines follow it.
func tailLine(r io.ReaderAt, size int64) ([]byte, error) {
	for n := int64(tailChunk); ; n *= 2 {
		if n > size {
			n = size
		}
		buf := make([]byte, n)
		if _, err := r.ReadAt(buf, size-n); err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("audit: read journal: %w", err)
		}
		buf = trimSpace(buf)
		if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
			return trimSpace(buf[i+1:]), nil
		}
		if n == size {
			if len(buf) == 0 {
				return nil, nil
			}
			return buf, nil
		}
	}
}

// repairTail repairs a torn journal tail before a read of the last line. It
// checks one byte first, so the common case never reads the journal; only a
// journal that really ends mid-line is loaded whole to be repaired.
func repairTail(path string) error {
	ok, err := endsWithNewline(path)
	if err != nil || ok {
		return err
	}
	_, err = loadJournal(path)
	return err
}

// readLines calls fn once for every non-blank line in r. terminated reports
// whether the line ended with a newline of its own: the last line of a
// journal whose final append was torn does not.
func readLines(r io.Reader, fn func(line []byte, terminated bool) error) error {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			terminated := line[len(line)-1] == '\n'
			if trimmed := trimSpace(line); len(trimmed) > 0 {
				if ferr := fn(trimmed, terminated); ferr != nil {
					return ferr
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("audit: read journal: %w", err)
		}
	}
}

func trimSpace(b []byte) []byte {
	start := 0
	for start < len(b) && isSpace(b[start]) {
		start++
	}
	end := len(b)
	for end > start && isSpace(b[end-1]) {
		end--
	}
	return b[start:end]
}

func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}
