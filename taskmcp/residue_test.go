package taskmcp

import (
	"errors"
	"strings"
	"testing"
)

// The residue test closes the below-floor branch the gate baselined
// (crux#595): LeaseTokenWrongScopeError's numbered form.

func TestLeaseTokenWrongScopeError(t *testing.T) {
	err := LeaseTokenWrongScopeError("task-1", "owner/repo", 42)
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("numbered form: %v does not wrap ErrForbidden", err)
	}
	if got := err.Error(); !strings.Contains(got, "task-1 owner/repo#42") {
		t.Errorf("numbered form = %q", got)
	}
	err = LeaseTokenWrongScopeError("task-1", "owner/repo", 0)
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("unnumbered form: %v does not wrap ErrForbidden", err)
	}
	if got := err.Error(); !strings.Contains(got, "task-1 owner/repo") || strings.Contains(got, "#") {
		t.Errorf("unnumbered form = %q", got)
	}
}
