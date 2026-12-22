// Version reporting for the sidecar runtime (#279). The wire API is
// same-version only — a client and a server must come from the same release
// or the same commit — so a Runtime knows the version of the crux module it
// was linked from (Version, filled by Wrap) and compares it with the
// server's Health.Build: Ready warns through Logger on a mismatch, and
// CheckVersion hands the verdict to a host that wants to refuse instead.

package client

import (
	"context"
	"runtime/debug"

	"github.com/hivecommons/crux/api"
)

// modulePath is this module's import path, the key build info reports its
// version under.
const modulePath = "github.com/hivecommons/crux"

// ModuleVersion reports the version of this module as linked into the
// running process: the dependency's version when a host linked crux (a
// release tag, or a pseudo-version when riding a branch), "" when the build
// carries none (a plain `go build` or `go test` of a checkout, a local
// replace) — which is the form the same-version policy treats as "cannot
// check", never as a mismatch.
func ModuleVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	if info.Main.Path == modulePath {
		return knownVersion(info.Main.Version)
	}
	for _, d := range info.Deps {
		if d.Path != modulePath {
			continue
		}
		if d.Replace != nil {
			return knownVersion(d.Replace.Version)
		}
		return knownVersion(d.Version)
	}
	return ""
}

// knownVersion maps the markers build info uses for "no version" to "",
// the form api.CheckVersion treats as unknown.
func knownVersion(v string) string {
	if v == "" || v == "(devel)" {
		return ""
	}
	return v
}

// CheckVersion applies the wire API's same-version policy (#279) against
// the live server: it fetches /v1/health and compares Health.Build with
// r.Version. It returns nil when both are the same release or the same
// commit, or when either names no version, and an error wrapping
// api.ErrVersionMismatch (naming both builds) when they are known and
// differ — the strict form of the policy, for a host that wants to refuse
// the skew rather than warn. A health failure is returned as it is: the
// server's answer is the check.
func (r *Runtime) CheckVersion(ctx context.Context) error {
	h, err := r.c.Health(ctx)
	if err != nil {
		return err
	}
	return api.CheckVersion(r.Version, h.Build)
}

// warnVersionSkew logs the same-version warning once the server is up.
// Ready calls it best effort: a context that ended with the wait, or a
// health route that fails, skips the warning rather than failing a runtime
// that is up.
func (r *Runtime) warnVersionSkew(ctx context.Context) {
	if r.Version == "" {
		return
	}
	h, err := r.c.Health(ctx)
	if err != nil {
		return
	}
	if err := api.CheckVersion(r.Version, h.Build); err != nil {
		r.logger().Warn("crux server build differs from this client; the /v1 wire API is same-version only",
			"client", r.Version, "server", h.Build)
	}
}
