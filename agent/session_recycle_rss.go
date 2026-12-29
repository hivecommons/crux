package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Where the session-recycle RSS sample comes from. Linux reads /proc. darwin
// has none, so there the process tree comes from one ps listing (crux#499):
// releases build with CGO_ENABLED=0, which rules out libproc. The choice is
// made at run time rather than by build tag so the Linux lanes compile and
// cover the ps path too.

// sessionRecyclePSPath is the ps to fall back on when procRoot is not
// readable; "" means this host has no fallback. A var for tests, like procRoot.
var sessionRecyclePSPath = map[string]string{"darwin": "/bin/ps"}[runtime.GOOS]

// psSampleTimeout keeps a hung ps from stalling the health tick.
const psSampleTimeout = 5 * time.Second

// sessionTreeRSSMB samples the RSS (MiB) of the process tree under rootPid.
// An error means this host could not be measured; 0 with no error means there
// is nothing to read (no pane yet, or the process is gone).
func sessionTreeRSSMB(ctx context.Context, rootPid int) (int, error) {
	if fi, err := os.Stat(procRoot); err == nil && fi.IsDir() {
		return procTreeRSSMB(procRoot, rootPid), nil
	}
	if sessionRecyclePSPath == "" {
		return 0, fmt.Errorf("no readable proc mount at %s", procRoot)
	}
	if rootPid <= 0 {
		return 0, nil
	}
	psCtx, cancel := context.WithTimeout(ctx, psSampleTimeout)
	defer cancel()
	out, err := exec.CommandContext(psCtx, sessionRecyclePSPath, "-axo", "pid=,ppid=,rss=").Output()
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil // shutting down, which says nothing about the host
		}
		return 0, fmt.Errorf("%s: %w", sessionRecyclePSPath, err)
	}
	return psTreeRSSMB(string(out), rootPid), nil
}

// psTreeRSSMB sums RSS over rootPid and its descendants in the output of
// `ps -axo pid=,ppid=,rss=`, where rss is in KiB. Lines that do not parse are
// skipped.
func psTreeRSSMB(listing string, rootPid int) int {
	children := map[int][]int{}
	rssKB := map[int]int{}
	for _, line := range strings.Split(listing, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			continue
		}
		pid, pidErr := strconv.Atoi(fields[0])
		ppid, ppidErr := strconv.Atoi(fields[1])
		kb, kbErr := strconv.Atoi(fields[2])
		if pidErr != nil || ppidErr != nil || kbErr != nil || pid <= 0 {
			continue
		}
		children[ppid] = append(children[ppid], pid)
		rssKB[pid] = kb
	}
	return treeRSSMB(children, rootPid, func(pid int) int { return rssKB[pid] })
}

// treeRSSMB sums rssKB over rootPid and every descendant in children, in MiB.
func treeRSSMB(children map[int][]int, rootPid int, rssKB func(pid int) int) int {
	if rootPid <= 0 {
		return 0
	}
	totalKB := 0
	seen := map[int]bool{}
	stack := []int{rootPid}
	for len(stack) > 0 {
		pid := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		totalKB += rssKB(pid)
		stack = append(stack, children[pid]...)
	}
	return totalKB / 1024
}
