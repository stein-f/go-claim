package claim

import (
	"strings"
	"testing"
)

func TestProgramExtraPages(t *testing.T) {
	cases := []struct {
		total int
		want  uint32
	}{
		{total: 0, want: 0},
		{total: 1, want: 0},
		{total: 2048, want: 0},
		{total: 2049, want: 1},
		{total: 4096, want: 1},
		{total: 4097, want: 2},
		{total: 6144, want: 2},
		{total: 8192, want: 3},
	}
	for _, tc := range cases {
		if got := programExtraPages(tc.total); got != tc.want {
			t.Errorf("programExtraPages(%d) = %d, want %d", tc.total, got, tc.want)
		}
	}
}

func TestLoadFactorySpec(t *testing.T) {
	spec, err := loadFactorySpec()
	if err != nil {
		t.Fatalf("loadFactorySpec: %v", err)
	}
	// TEAL source decodes to assembler-ready text beginning with a pragma.
	if !strings.HasPrefix(string(spec.approvalTEAL), "#pragma version") {
		t.Errorf("approval TEAL missing pragma header: %.20q", spec.approvalTEAL)
	}
	if len(spec.clearTEAL) == 0 {
		t.Error("clear TEAL is empty")
	}
	// Schema must match the embedded ARC-32 spec (global: 1 uint, 2 bytes).
	if spec.globalUints != 1 || spec.globalBytes != 2 {
		t.Errorf("global schema: got uints=%d bytes=%d, want 1/2", spec.globalUints, spec.globalBytes)
	}
	if spec.localUints != 0 || spec.localBytes != 0 {
		t.Errorf("local schema: got uints=%d bytes=%d, want 0/0", spec.localUints, spec.localBytes)
	}
}
