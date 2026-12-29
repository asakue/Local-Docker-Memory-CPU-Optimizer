package cli

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"dockertrim/internal/analyzer"

	"github.com/charmbracelet/lipgloss"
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

func TestTruncateAndPadRightDisplayWidth(t *testing.T) {
	cyrillic := "контейнер-базы-данных-очень-длинное-имя"
	tr := Truncate(cyrillic, 10)
	if !utf8.ValidString(tr) {
		t.Fatalf("Truncate produced invalid UTF-8: %q", tr)
	}
	if w := lipgloss.Width(tr); w != 10 {
		t.Errorf("Truncate display width = %d, want 10 (%q)", w, tr)
	}

	// Verify [✓] and [ ] pad to identical display width (previously broken by %-4s)
	pChecked := PadRight("[✓]", 4)
	pUnchecked := PadRight("[ ]", 4)
	if lipgloss.Width(pChecked) != 4 || lipgloss.Width(pUnchecked) != 4 {
		t.Errorf("expected both checkboxes width 4, got checked=%d unchecked=%d", lipgloss.Width(pChecked), lipgloss.Width(pUnchecked))
	}

	// Verify ANSI-styled Cyrillic pads to exact visual width
	styled := lipgloss.NewStyle().Foreground(lipgloss.Color("#00FF87")).Render("[БЕЗОПАСНО]")
	padded := PadRight(styled, 16)
	if w := lipgloss.Width(padded); w != 16 {
		t.Errorf("ANSI PadRight display width = %d, want 16", w)
	}
}

func TestWriteJSONAndSummary(t *testing.T) {
	report := analyzer.SystemReport{
		HostTotalRAM:     16 * 1024 * 1024 * 1024,
		HostUsedRAM:      8 * 1024 * 1024 * 1024,
		ContainersTotal:  2,
		ContainersActive: 2,
		IdleContainers:   1,
		IdleRAMWasted:    256 * 1024 * 1024,
		OOMAlertCount:    1,
		Containers: []analyzer.ContainerMetrics{
			{Name: "idle-cache", Project: "app", IsIdle: true, IdleDuration: 4 * time.Hour, MemoryUsage: 256 * 1024 * 1024},
			{Name: "hot-db", Project: "app", IsOOMCritical: true, MemoryPercent: 95.0, MemoryUsage: 950 * 1024 * 1024, MemoryLimit: 1024 * 1024 * 1024},
		},
		Disk: analyzer.CalculateDiskSummary([]analyzer.ReclaimableItem{
			{ID: "bc", Name: "Build Cache", Category: "Build Cache", Size: 1024 * 1024, Description: "test"},
		}, 2048*1024),
	}

	var jsonBuf bytes.Buffer
	if err := WriteJSON(&jsonBuf, report); err != nil {
		t.Fatalf("WriteJSON failed: %v", err)
	}
	var decoded analyzer.SystemReport
	if err := json.Unmarshal(jsonBuf.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
	if decoded.IdleContainers != 1 || decoded.OOMAlertCount != 1 {
		t.Errorf("decoded report mismatch: %+v", decoded)
	}

	var summaryBuf bytes.Buffer
	WriteSummary(&summaryBuf, report)
	out := summaryBuf.String()
	for _, want := range []string{"DOCKERTRIM", "idle-cache", "hot-db", "Build Cache", "1.0 MB"} {
		if !strings.Contains(out, want) {
			t.Errorf("summary output missing %q", want)
		}
	}
}
