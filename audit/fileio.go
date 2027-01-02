package audit

import (
	"bufio"
	"bytes"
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

func readLines(r io.Reader, fn func([]byte) error) error {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if trimmed := trimSpace(line); len(trimmed) > 0 {
				if ferr := fn(trimmed); ferr != nil {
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
