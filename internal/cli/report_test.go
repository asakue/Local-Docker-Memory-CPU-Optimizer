package cli

import (
	"math"
	"testing"
)

func TestFormatBytesAndSigned(t *testing.T) {
	tests := []struct {
		in   uint64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1024, "1.0 KB"},
		{1536 * 1024, "1.5 MB"},
		{2 * 1024 * 1024 * 1024, "2.0 GB"},
		{math.MaxUint64, "16.0 EB"},
	}

	for _, tt := range tests {
		if got := FormatBytes(tt.in); got != tt.want {
			t.Errorf("FormatBytes(%d) = %q, want %q", tt.in, got, tt.want)
		}
	}

	if got := FormatBytesSigned(-500); got != "0 B" {
		t.Errorf("FormatBytesSigned(-500) = %q, want \"0 B\"", got)
	}
	if got := FormatBytesSigned(0); got != "0 B" {
		t.Errorf("FormatBytesSigned(0) = %q, want \"0 B\"", got)
	}
	if got := FormatBytesSigned(2048); got != "2.0 KB" {
		t.Errorf("FormatBytesSigned(2048) = %q, want \"2.0 KB\"", got)
	}
}
