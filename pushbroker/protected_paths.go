package pushbroker

import (
	"path/filepath"
	"slices"
	"strings"
)

// unconfiguredHostPaths are the Hive repository's own files. They were part of
// the built-in list before a host could supply its paths, and still apply when
// the host has configured none, so upgrading crux alone unprotects nothing
// (crux#751). Do not add to them: a host's paths belong in its
// agent_sandbox.protected_paths.
var unconfiguredHostPaths = []string{
	"bin/gh-wrapper.sh",
	"deploy/bin/gh-wrapper.sh",
	"policies/",
	"hive.yaml.dashboard",
}

// EffectiveProtectedPaths is the list a push is judged by: always
// DefaultProtectedPaths, plus the host's own paths. host is
// agent_sandbox.protected_paths: nil means the host configured none and gets
// unconfiguredHostPaths; a non-nil list, including an empty one, is used
// instead of them. Blank entries are dropped. The result is a fresh slice.
func EffectiveProtectedPaths(host *[]string) []string {
	extra := unconfiguredHostPaths
	if host != nil {
		extra = *host
	}
	out := slices.Clone(DefaultProtectedPaths)
	for _, p := range extra {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func ProtectedPathViolations(files, protected []string) []string {
	var rejected []string
	for _, file := range files {
		clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(file)), "./")
		for _, guard := range protected {
			g := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(guard)), "./")
			if strings.HasSuffix(guard, "/") || strings.HasSuffix(g, "/") {
				g = strings.TrimSuffix(g, "/") + "/"
				if strings.HasPrefix(clean, g) {
					rejected = append(rejected, clean)
					break
				}
				continue
			}
			if clean == g || strings.HasPrefix(clean, strings.TrimSuffix(g, "/")+"/") && strings.HasSuffix(guard, "/") {
				rejected = append(rejected, clean)
				break
			}
		}
	}
	return rejected
}
