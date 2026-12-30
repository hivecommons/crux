package config

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

// Where `crux serve` listens and how a client finds it (Crux Stage 3,
// hivecommons/hive#13536; src/docs/design/crux.md "Stage 3"). These are
// process-level settings, not hive.yaml keys: the server is started by an
// operator or a harness, and the client is pointed at it by flag or
// environment. Nothing here is reachable from Config, so the settings-parity
// walk never sees it.
const (
	// ServeSocketEnvVar overrides the default unix socket path for
	// `crux serve` and for a client that is given no --server.
	ServeSocketEnvVar = "CRUX_SOCKET"
	// ServerEnvVar is the address a `crux` client talks to instead of building
	// an in-process runtime: `unix:///path`, an absolute socket path, or
	// `host:port` / `http://host:port` for a TCP listener.
	ServerEnvVar = "CRUX_SERVER"
	// ServeTokenEnvVar is the bearer token the server requires and the client
	// presents. A TCP listener refuses to start without one.
	ServeTokenEnvVar = "CRUX_TOKEN"
	// ServeOperatorNameEnvVar names the principal the control token stands
	// for on the work-services routes (serve.CallerFrom); the server
	// defaults it when unset.
	ServeOperatorNameEnvVar = "CRUX_OPERATOR_NAME"
	// CheckoutAllowlistEnvVar is the comma-separated list of repository URL
	// prefixes the pinned-checkout work service may clone; unset or empty
	// leaves the service off (every request is refused).
	CheckoutAllowlistEnvVar = "CRUX_CHECKOUT_ALLOWLIST"
	// CheckoutDirEnvVar overrides where pinned checkouts live (default
	// <work dir>/checkouts).
	CheckoutDirEnvVar = "CRUX_CHECKOUT_DIR"
	// CheckoutMaxBytesEnvVar is the server ceiling, in bytes, on a
	// checkout's clone plus worktree and the cap when a request names none
	// (default 5 GiB).
	CheckoutMaxBytesEnvVar = "CRUX_CHECKOUT_MAX_BYTES"
	// CheckoutTokenEnvVar is the token the pinned-checkout service hands to
	// git, through a credential helper, for private https repositories.
	// There is no flag: a token on the command line is visible to every
	// process on the host.
	CheckoutTokenEnvVar = "CRUX_CHECKOUT_TOKEN"
	// ServeSocketName is the socket file name under ServeSocketDir.
	ServeSocketName = "crux.sock"
	// ServeSocketDirName is the per-user directory under $XDG_RUNTIME_DIR or
	// the system temp dir that holds the socket.
	ServeSocketDirName = "crux"
	// ServeSocketMode is the permission the server sets on its socket file:
	// owner only, since a unix socket with no token is authenticated by the
	// file system alone.
	ServeSocketMode os.FileMode = 0o600
	// ServeSocketDirMode is the permission for a socket directory the server
	// creates.
	ServeSocketDirMode os.FileMode = 0o700
)

// ServeConfig is what `crux serve` listens on. Zero values mean "unix socket
// at DefaultServeSocket, no TCP".
type ServeConfig struct {
	// Socket is the unix socket path. Empty selects DefaultServeSocket().
	Socket string
	// Listen is an optional TCP host:port. It is refused without a Token,
	// and refused on a non-loopback host: the listener is plain http, so
	// the token would cross the network in cleartext. Remote access goes
	// through a TLS-terminating proxy that dials the loopback listener.
	Listen string
	// Token is the bearer token every request must carry. Optional on the
	// socket (the file mode is the credential), required for Listen.
	Token string
}

// Validate applies the defaults and the fail-closed rules: no TCP without a
// token, and no TCP off loopback (the same rule the client applies in
// api.ParseAddress: a bearer token travels over plain http only to the
// local machine).
func (c *ServeConfig) Validate() error {
	if c.Socket == "" {
		c.Socket = DefaultServeSocket()
	}
	if c.Listen != "" && c.Token == "" {
		return fmt.Errorf("a TCP listener on %s needs a bearer token (--token or %s); refusing to serve the runtime unauthenticated", c.Listen, ServeTokenEnvVar)
	}
	if c.Listen != "" && !loopbackHost(c.Listen) {
		return fmt.Errorf("listen %s: a TCP listener must bind a loopback address (127.0.0.1, [::1] or localhost); the listener is plain http and the bearer token would cross the network in cleartext — put a TLS-terminating proxy in front for remote access", c.Listen)
	}
	return nil
}

// loopbackHost reports whether hostport (host:port, or a bare host) names
// the loopback interface. It is this package's stdlib-only copy of
// api.LoopbackHost (crux#550): config is the stdlib-only leaf
// (docs/MODULE.md, enforced by import_gate_test.go), so it cannot import
// crux/api for one host check. The two must stay in agreement — the table
// test next to it carries api's TestLoopbackHost cases so a divergence
// fails here, and api's own test carries the same table in the other
// direction.
func loopbackHost(hostport string) bool {
	if ip, err := netip.ParseAddr(hostport); err == nil {
		return ip.Unmap().IsLoopback()
	}
	host := hostport
	if h, _, ok := splitHostPort(hostport); ok {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return ip.Unmap().IsLoopback()
}

// splitHostPort is net.SplitHostPort's shape without importing net, matching
// the api package's helper of the same name.
func splitHostPort(s string) (host, port string, ok bool) {
	i := strings.LastIndex(s, ":")
	if i < 0 || i == len(s)-1 {
		return "", "", false
	}
	host, port = s[:i], s[i+1:]
	for _, r := range port {
		if r < '0' || r > '9' {
			return "", "", false
		}
	}
	if strings.HasPrefix(host, "[") != strings.HasSuffix(host, "]") {
		return "", "", false
	}
	return host, port, true
}

// DefaultServeSocket is the socket path `crux serve` and the client agree on
// when neither is told otherwise: $CRUX_SOCKET if set, else
// $XDG_RUNTIME_DIR/crux/crux.sock, else <tmp>/crux-<uid>/crux.sock. The uid
// in the temp-dir fallback keeps two users on one host from colliding on a
// shared /tmp.
func DefaultServeSocket() string {
	if p := os.Getenv(ServeSocketEnvVar); p != "" {
		return p
	}
	return filepath.Join(DefaultServeSocketDir(), ServeSocketName)
}

// DefaultServeSocketDir is the directory DefaultServeSocket places the socket
// in; see there for the rule.
func DefaultServeSocketDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, ServeSocketDirName)
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("%s-%d", ServeSocketDirName, os.Getuid()))
}
