package claude

import "testing"

// The residue tests close the below-floor functions the gate baselined
// (crux#595): profileEndpoint's default arm (the override seam is always
// set in the profile tests) and CredentialVerdict.String, which only other
// packages' suites called.

func TestProfileEndpointDefault(t *testing.T) {
	prev := profileEndpointOverride
	profileEndpointOverride = ""
	t.Cleanup(func() { profileEndpointOverride = prev })
	if got := profileEndpoint(); got != ProfileURL {
		t.Errorf("profileEndpoint() with no override = %q, want %q", got, ProfileURL)
	}
	profileEndpointOverride = "https://example.test/profile"
	if got := profileEndpoint(); got != "https://example.test/profile" {
		t.Errorf("profileEndpoint() with an override = %q", got)
	}
}

func TestCredentialVerdictString(t *testing.T) {
	for _, tc := range []struct {
		v    CredentialVerdict
		want string
	}{
		{CredentialAccepted, "accepted"},
		{CredentialRejected, "rejected"},
		{CredentialInconclusive, "inconclusive"},
		{CredentialVerdict(99), "inconclusive"},
	} {
		if got := tc.v.String(); got != tc.want {
			t.Errorf("CredentialVerdict(%d).String() = %q, want %q", tc.v, got, tc.want)
		}
	}
}
