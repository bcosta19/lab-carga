package system

import "testing"

func TestRemainingCPUs(t *testing.T) {
	if got := RemainingCPUs(8, "2-4,6", "7"); got != "0,1,5" {
		t.Fatalf("núcleos restantes = %q", got)
	}
	if got := RemainingCPUs(2, "0-1"); got != "" {
		t.Fatalf("esperava conjunto vazio, recebeu %q", got)
	}
}
