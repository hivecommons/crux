package logscrub

import (
	"strings"
	"testing"
)

// Fixture values are assembled at runtime so the literal strings never
// resemble a real credential to repository scanners.
var (
	fakeSlackWebhookURL = "https://hooks.slack.com/" + "services/T00000000/B00000000/" + "abcdefghijklmnopqrstuvwx"
	fakeSlackBotToken   = "xox" + "b-123456789012-abcdefghijklmnop"
	fakeSlackAppToken   = "xa" + "pp-123456789012-abcdefghijklmnop"
	fakeSlackUserToken  = "xox" + "p-123456789012-abcdefghijklmnop"
	fakeGoogleAPIKey    = "AIza" + strings.Repeat("A", 35) // AIza + exactly 35 chars
	fakeGitLabToken     = "glp" + "at-" + strings.Repeat("a", 20)
)

func TestScrubStringCredentialPatterns(t *testing.T) {
	cases := []string{
		"github ghp_abcdefghijklmnopqrstuvwxyz123456",
		"gitlab " + fakeGitLabToken,
		"oauth gho_abcdefghijklmnopqrstuvwxyz123456",
		"oauth underscore gho_ab_cdEF1234",
		"server ghs_abcdefghijklmnopqrstuvwxyz123456",
		"jwt eyJaaaaaaaaaaaaaaaaaaaa.bbbbbbbbbbbbbbbbbbbb.cccccccccccccccccccc",
		"aws AKIA1234567890ABCDEF",
		"auth Bearer abcdefghijklmnopqrstuvwxyz0123456789",
		"pem -----BEGIN PRIVATE KEY-----\nabc123\n-----END PRIVATE KEY-----",
		"encrypted -----BEGIN ENCRYPTED PRIVATE KEY-----\nabc123\n-----END ENCRYPTED PRIVATE KEY-----",
		"pgp -----BEGIN PGP PRIVATE KEY BLOCK-----\nabc123\n-----END PGP PRIVATE KEY BLOCK-----",
		"canary HIVE-CANARY-0123456789abcdef0123456789abcdef0123456789abcdef",
		"slack hook " + fakeSlackWebhookURL,
		"discord hook https://discord.com/api/webhooks/123456789012345678/abcdefghijklmnopqrstuvwxyz_0123456789",
		"discord app hook https://discordapp.com/api/webhooks/123456789012345678/abcdefghijklmnopqrstuvwxyz_0123456789",
		"slack token " + fakeSlackBotToken,
		"slack app token " + fakeSlackAppToken,
	}
	for _, in := range cases {
		out := ScrubString(in)
		if !strings.Contains(out, redacted) {
			t.Fatalf("%q was not redacted: %q", in, out)
		}
		if strings.Contains(out, "abcdefghijklmnopqrstuvwxyz123456") || strings.Contains(out, "AKIA1234567890ABCDEF") || strings.Contains(out, "abc123") {
			t.Fatalf("secret material leaked after scrub: %q", out)
		}
	}
}

func TestScrubStringWebhookAndSlackPatterns(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "slack hook",
			in:   "url " + fakeSlackWebhookURL,
			want: "url " + redacted,
		},
		{
			name: "discord hook",
			in:   "url https://discord.com/api/webhooks/123456789012345678/abcdefghijklmnopqrstuvwxyz_0123456789",
			want: "url " + redacted,
		},
		{
			name: "discord app hook",
			in:   "url https://discordapp.com/api/webhooks/123456789012345678/abcdefghijklmnopqrstuvwxyz_0123456789",
			want: "url " + redacted,
		},
		{
			name: "slack token",
			in:   "token " + fakeSlackUserToken,
			want: "token " + redacted,
		},
		{
			name: "slack app token",
			in:   "token " + fakeSlackAppToken,
			want: "token " + redacted,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := ScrubString(tt.in); got != tt.want {
				t.Fatalf("ScrubString = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestScrubStringWebhookPatternsLeaveOrdinaryURLs(t *testing.T) {
	cases := []string{
		"https://hooks.slack.com/help",
		"https://hooks.slack.com/services",
		"https://example.com/api/webhooks/123456789012345678/abcdefghijklmnopqrstuvwxyz_0123456789",
		"https://discord.com/developers/docs/resources/webhook",
		"https://discord.com/api/webhooks/not-numeric/abcdefghijklmnopqrstuvwxyz_0123456789",
		"xoxo-ordinary-text",
		"xapp-short",
	}
	for _, in := range cases {
		t.Run(in, func(t *testing.T) {
			if got := ScrubString(in); got != in {
				t.Fatalf("ScrubString altered ordinary value: got %q", got)
			}
		})
	}
}

func TestScrubStringAPIKeyKeepsBoundary(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"short hive key", "sk-hive-qa", redacted},
		{"after space", "key sk-" + "abcdefghijkl", "key " + redacted},
		{"quoted", `KEY='sk-` + `abcdefghijkl'`, `KEY='` + redacted + `'`},
		{"inside identifier", "module task-sk-flow ok", "module task-sk-flow ok"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := ScrubString(tt.in); got != tt.want {
				t.Fatalf("ScrubString = %q, want %q", got, tt.want)
			}
		})
	}
	if got, want := ScrubString("key sk-hive-qa", WithMarkers()), "key <redacted:api-key>"; got != want {
		t.Fatalf("marked = %q, want %q", got, want)
	}
}

func TestScrubStringSlackTokenWithoutDigitIsProse(t *testing.T) {
	for _, in := range []string{"xoxb-abcdefghijklmnop", "xapp-abcdefghijklmnop"} {
		if got := ScrubString(in); got != in {
			t.Fatalf("ScrubString(%q) = %q, want unchanged", in, got)
		}
	}
}

func TestScrubStringGoogleAPIKeyShape(t *testing.T) {
	if got, want := ScrubString("gkey "+fakeGoogleAPIKey), "gkey "+redacted; got != want {
		t.Fatalf("ScrubString = %q, want %q", got, want)
	}
	if got, want := ScrubString("gkey "+fakeGoogleAPIKey, WithMarkers()), "gkey <redacted:google-api-key>"; got != want {
		t.Fatalf("ScrubString marked = %q, want %q", got, want)
	}
	for _, in := range []string{
		"AIza in prose",
		"AIza" + strings.Repeat("A", 20),
		"AIza" + strings.Repeat("A", 40),
	} {
		t.Run(in, func(t *testing.T) {
			if got := ScrubString(in); got != in {
				t.Fatalf("ScrubString(%q) = %q, want unchanged", in, got)
			}
			if got := ScrubString(in, WithMarkers()); got != in {
				t.Fatalf("ScrubString marked(%q) = %q, want unchanged", in, got)
			}
		})
	}
}

func TestScrubStringMarkedMode(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "github token",
			in:   "token ghs_abcdefghijklmnopqrstuvwxyz123456",
			want: "token <redacted:github-token>",
		},
		{
			name: "bearer token",
			in:   "header Authorization: Bearer test-token-1234567890",
			want: "header Authorization: <redacted:bearer-token>",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := ScrubString(tt.in, WithMarkers()); got != tt.want {
				t.Fatalf("ScrubString marked = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestBearerPatternKeepsExistingTokenCharacterCoverage(t *testing.T) {
	cases := []string{
		"Authorization: Bearer _abcdefghijklmnop",
		"Authorization: Bearer -abcdefghijklmnop",
		"Authorization: Bearer .abcdefghijklmnop",
	}
	for _, in := range cases {
		t.Run(in, func(t *testing.T) {
			if got := ScrubString(in, WithMarkers()); got != "Authorization: <redacted:bearer-token>" {
				t.Fatalf("ScrubString marked = %q, want bearer marker", got)
			}
		})
	}
}

func TestScrubStringDefaultKeepsLogRedactionShape(t *testing.T) {
	in := "header Authorization: Bearer test-token-1234567890"
	want := "header Authorization: " + redacted
	if got := ScrubString(in); got != want {
		t.Fatalf("ScrubString default = %q, want %q", got, want)
	}
}

func TestBearerPatternLeavesPlaceholdersUnchanged(t *testing.T) {
	cases := []string{
		`stdin_config="$(printf 'header = "Authorization: Bearer %s"\n' "$LLMMAN_TOKEN_VALUE")"`,
		`header = "Authorization: Bearer %q"`,
		`header = "Authorization: Bearer %v"`,
		`header = "Authorization: Bearer $TOKEN"`,
		`header = "Authorization: Bearer ${TOKEN}"`,
		`header = "Authorization: Bearer {{ .Token }}"`,
	}
	for _, in := range cases {
		t.Run(in, func(t *testing.T) {
			if got := ScrubString(in); got != in {
				t.Fatalf("ScrubString default altered placeholder: got %q", got)
			}
			if got := ScrubString(in, WithMarkers()); got != in {
				t.Fatalf("ScrubString marked altered placeholder: got %q", got)
			}
		})
	}
}

func TestBearerRegressionMarkedMode(t *testing.T) {
	formatLine := `stdin_config="$(printf 'header = "Authorization: Bearer %s"\n' "$LLMMAN_TOKEN_VALUE")"`
	if got := ScrubString(formatLine, WithMarkers()); got != formatLine {
		t.Fatalf("format placeholder line was scrubbed: %q", got)
	}

	fixtureLine := `grep -q 'Authorization: Bearer test-token-1234567890' curl.stdin`
	want := `grep -q 'Authorization: <redacted:bearer-token>' curl.stdin`
	if got := ScrubString(fixtureLine, WithMarkers()); got != want {
		t.Fatalf("fixture bearer token marked = %q, want %q", got, want)
	}
}

func TestScrubStringLeavesOrdinaryHyphenatedWords(t *testing.T) {
	cases := []string{
		"risk-free planning",
		"desk-top notes",
		"task-list item",
		"sk-learn example",
	}
	for _, in := range cases {
		t.Run(in, func(t *testing.T) {
			if got := ScrubString(in, WithMarkers()); got != in {
				t.Fatalf("ScrubString marked altered prose: got %q", got)
			}
			if got := ScrubString(in); got != in {
				t.Fatalf("ScrubString default altered prose: got %q", got)
			}
		})
	}
}
