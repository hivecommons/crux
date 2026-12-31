// Package streamtail computes the unseen part of a polled output window.
package streamtail

// Fresh returns the lines of cur that were not already seen in prev, treating
// both as windows onto the same append-only buffer: the longest suffix of prev
// that is a prefix of cur is the overlap.
func Fresh(prev, cur []string) []string {
	fresh, _ := FreshGap(prev, cur)
	return fresh
}

// FreshGap is Fresh that also reports whether the windows lost continuity:
// both are non-empty and share no line, so whatever was written between them
// is gone (or cur is a different buffer). Fresh then returns all of cur.
func FreshGap(prev, cur []string) (fresh []string, lost bool) {
	max := len(prev)
	if len(cur) < max {
		max = len(cur)
	}
	for k := max; k > 0; k-- {
		if equalLines(prev[len(prev)-k:], cur[:k]) {
			return cur[k:], false
		}
	}
	return cur, len(prev) > 0 && len(cur) > 0
}

// SeqGap is how many lines a by-position read skipped: a read from seq that
// returned got lines and the next position next covered next-seq positions,
// and any it did not return were overwritten before the read. 0 when nothing
// was skipped or the buffer restarted below seq.
func SeqGap(seq, next uint64, got int) uint64 {
	if next <= seq || next-seq <= uint64(got) { // #nosec G115 -- got is a returned-line count, non-negative by contract; a negative would wrap huge and take this zero branch anyway
		return 0
	}
	return next - seq - uint64(got) // #nosec G115 -- got is non-negative here: a negative wrapped huge and returned above
}

func equalLines(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
