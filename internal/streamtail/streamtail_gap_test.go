package streamtail

import (
	"strings"
	"testing"
)

func TestFreshGap(t *testing.T) {
	cases := []struct {
		name      string
		prev, cur []string
		want      []string
		lost      bool
	}{
		{"first window", nil, []string{"a"}, []string{"a"}, false},
		{"overlap", []string{"a", "b"}, []string{"b", "c"}, []string{"c"}, false},
		{"unchanged", []string{"a", "b"}, []string{"a", "b"}, nil, false},
		{"no overlap", []string{"a", "b"}, []string{"x", "y"}, []string{"x", "y"}, true},
		{"emptied", []string{"a"}, nil, nil, false},
	}
	for _, c := range cases {
		got, lost := FreshGap(c.prev, c.cur)
		if strings.Join(got, ",") != strings.Join(c.want, ",") || lost != c.lost {
			t.Errorf("%s: FreshGap(%v, %v) = %v, %t; want %v, %t", c.name, c.prev, c.cur, got, lost, c.want, c.lost)
		}
	}
}

func TestSeqGap(t *testing.T) {
	cases := []struct {
		name      string
		seq, next uint64
		got       int
		want      uint64
	}{
		{"nothing new", 5, 5, 0, 0},
		{"contiguous", 5, 8, 3, 0},
		{"wrapped", 2, 8, 4, 2},
		{"buffer restarted below seq", 10, 3, 3, 0},
		// A negative count cannot happen from a real read (the reader returns
		// what it got); pinned here because SeqGap's uint64(got) conversions
		// rely on it wrapping huge and taking the zero branch.
		{"negative count", 5, 8, -1, 0},
	}
	for _, c := range cases {
		if got := SeqGap(c.seq, c.next, c.got); got != c.want {
			t.Errorf("%s: SeqGap(%d, %d, %d) = %d, want %d", c.name, c.seq, c.next, c.got, got, c.want)
		}
	}
}
