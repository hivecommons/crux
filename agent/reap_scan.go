package agent

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// processVisitor is called once for each process a scan can inspect. environ is
// the NUL-separated environment, read only when asked for and "" when the host
// does not give it up.
type processVisitor func(pid int, cmdline string, environ func() string)

// processScan is how the reaper lists processes: procfs on Linux, sysctl on
// darwin. A var so tests can put scanProcFS and a fake procRoot in its place.
var processScan = scanHostProcesses

// scanProcFS visits every process under procRoot.
func scanProcFS(visit processVisitor) error {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join(procRoot, entry.Name())

		// cmdline is NUL-separated; read it raw.
		cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline")) // #nosec G304 -- walks the kernel's /proc/<pid> entries from readdir names; the cmdline is only matched against known markers
		if err != nil || len(cmdline) == 0 {
			continue
		}
		visit(pid, strings.ReplaceAll(string(cmdline), "\x00", " "), func() string {
			environ, err := os.ReadFile(filepath.Join(dir, "environ")) // #nosec G304 -- walks the kernel's /proc/<pid> entries from readdir names; the environ is only matched against known markers
			if err != nil {
				return ""
			}
			return string(environ)
		})
	}
	return nil
}

// parseProcArgs2 splits darwin's kern.procargs2 buffer: a native-endian argc,
// the executable path padded with NULs, argc arguments, then the environment,
// ended by an empty string. The environment keeps procfs's NUL-separated form
// and is "" when the kernel left it out.
func parseProcArgs2(buf []byte) (cmdline, environ string, ok bool) {
	if len(buf) < 4 {
		return "", "", false
	}
	argc := int(binary.NativeEndian.Uint32(buf))
	_, rest, found := strings.Cut(string(buf[4:]), "\x00")
	if !found {
		return "", "", false
	}
	fields := strings.Split(strings.TrimLeft(rest, "\x00"), "\x00")
	if argc <= 0 || argc > len(fields) {
		return "", "", false
	}
	env := fields[argc:]
	if end := slices.Index(env, ""); end >= 0 {
		env = env[:end]
	}
	return strings.Join(fields[:argc], " "), strings.Join(env, "\x00"), true
}
