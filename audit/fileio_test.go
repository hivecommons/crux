package audit

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// countingReaderAt records how many bytes tailLine asked for.
type countingReaderAt struct {
	r    *bytes.Reader
	read int64
}

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	c.read += int64(len(p))
	return c.r.ReadAt(p, off)
}

// TestTailLineCostDoesNotGrowWithJournal pins #762: finding the head reads
// the same number of bytes whether the journal holds ten rows or ten thousand.
func TestTailLineCostDoesNotGrowWithJournal(t *testing.T) {
	row := `{"seq":1,"action":"a","hash":"` + strings.Repeat("0", 64) + `"}` + "\n"
	if len(row)*10000 <= tailChunk {
		t.Fatal("the large journal must exceed one tail read")
	}
	for _, rows := range []int{10, 10000} {
		data := []byte(strings.Repeat(row, rows))
		c := &countingReaderAt{r: bytes.NewReader(data)}
		line, err := tailLine(c, int64(len(data)))
		if err != nil || string(line) != strings.TrimSpace(row) {
			t.Fatalf("%d rows: tailLine = %q, %v", rows, line, err)
		}
		if c.read > tailChunk {
			t.Fatalf("%d rows: read %d bytes, want at most %d", rows, c.read, tailChunk)
		}
	}
}

func TestTailLineEdges(t *testing.T) {
	long := strings.Repeat("x", 3*tailChunk+7)
	for name, tc := range map[string]struct{ in, want string }{
		"empty":                {"", ""},
		"blank only":           {"\n \n\t\r\n", ""},
		"single no newline":    {"a", "a"},
		"trailing blank lines": {"a\nb\n\n  \n", "b"},
		"crlf":                 {"a\r\nb\r\n", "b"},
		"padded":               {"a\n  b  \n", "b"},
		"long newest line":     {"a\n" + long + "\n", long},
		"long only line":       {long, long},
		"long trailing blanks": {"a\n" + strings.Repeat(" \n", 2*tailChunk), "a"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := tailLine(strings.NewReader(tc.in), int64(len(tc.in)))
			if err != nil {
				t.Fatalf("tailLine: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("tailLine = %q, want %q", got, tc.want)
			}
			if tc.want == "" && got != nil {
				t.Fatalf("tailLine = %q, want nil", got)
			}
		})
	}
}

type errReaderAt struct{}

func (errReaderAt) ReadAt([]byte, int64) (int, error) { return 0, errors.New("boom") }

func TestTailLineReadError(t *testing.T) {
	if _, err := tailLine(errReaderAt{}, 10); err == nil {
		t.Fatal("read error was swallowed")
	}
}

func TestLastLineOpenError(t *testing.T) {
	// A directory opens but is not a journal.
	if _, err := lastLine(t.TempDir()); err == nil {
		t.Fatal("reading a directory succeeded")
	}
	// A path under a regular file cannot be opened.
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := lastLine(filepath.Join(file, "audit.jsonl")); err == nil {
		t.Fatal("opening under a file succeeded")
	}
}

// TestFileSinkHeadMatchesVerify checks the tail read returns the same head
// Verify reaches by reading every row, across many appends.
func TestFileSinkHeadMatchesVerify(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	chain, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	var last Record
	for i := 0; i < 200; i++ {
		if last, err = chain.Append(ctx, Record{Actor: "u", Subject: "s", Action: "a"}); err != nil {
			t.Fatalf("Append %d: %v", i, err)
		}
	}
	head, err := chain.Head(ctx)
	if err != nil || head.Seq != 200 || head.Hash != last.Hash || head.PrevHash != last.PrevHash || head.Action != "a" {
		t.Fatalf("Head = %+v, %v; want %+v", head, err, last)
	}
	report, err := Verify(path)
	if err != nil || !report.OK() || report.HeadSeq != head.Seq || report.HeadHash != head.Hash {
		t.Fatalf("Verify = %+v, %v", report, err)
	}
}
