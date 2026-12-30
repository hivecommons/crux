package podlint

import "testing"

// The residue test closes the below-floor function the gate baselined
// (crux#595): Violation.String, which only other packages' suites called.

func TestViolationString(t *testing.T) {
	v := Violation{Rule: RuleUniqueMountPath, Path: "spec.template.spec.containers[0].volumeMounts", Detail: "/data mounted twice"}
	want := RuleUniqueMountPath + ": spec.template.spec.containers[0].volumeMounts: /data mounted twice"
	if got := v.String(); got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}
