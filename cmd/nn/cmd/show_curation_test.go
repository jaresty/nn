package cmd

import (
	"strings"
	"testing"
)

func TestCaptureProtocolCurationDuringMaterialUse(t *testing.T) {
	p := findVirtualProtocol("virtual-nn-capture-discipline")
	if p == nil {
		t.Fatal("missing capture protocol")
	}
	for _, clause := range []string{"actually informs a decision or action", "is not rescue", "--clear-expires --since <modified>", "preserve any conditional expiry", "verified existing durable home", "Leave the source date intact"} {
		if !strings.Contains(p.Body, clause) {
			t.Errorf("missing curation rule: %q", clause)
		}
	}
}
