package tui

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"dockertrim/internal/analyzer"
	"dockertrim/internal/docker"

	tea "github.com/charmbracelet/bubbletea"
)

func TestTruncateAndPadRightUTF8(t *testing.T) {
	cyrillic := "контейнер-базы-данных-очень-длинное-имя"
	got := truncate(cyrillic, 10)
	if !utf8.ValidString(got) {
		t.Fatalf("truncate produced invalid UTF-8: %q", got)
	}
	if len([]rune(got)) != 10 {
		t.Errorf("expected 10 runes, got %d (%q)", len([]rune(got)), got)
	}

	padded := padRight("привет", 10)
	if len([]rune(padded)) != 10 {
		t.Errorf("expected padded rune length 10, got %d", len([]rune(padded)))
	}
}

func TestDoubleConfirmationForVolumePrune(t *testing.T) {
	m := NewModel(nil, analyzer.DefaultIdleConfig(), analyzer.DefaultOOMConfig(), true)
	// Load initial mock data directly
	msg := m.loadDataCmd(true)()
	next, _ := m.Update(msg)
	m = next.(Model)

	// Switch to Disk tab and select the dangerous Unused Volumes item
	m.currentTab = TabDisk
	volIdx := -1
	for i, it := range m.diskSummary.Items {
		if it.Risk == analyzer.RiskDangerous {
			volIdx = i
			m.diskSummary.Items[i].Selected = true
		}
	}
	if volIdx == -1 {
		t.Fatal("expected dangerous volume item in mock data")
	}

	// Press Enter -> opens step 1 modal
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if !m.modal.Active || !m.modal.IsDangerous || m.modal.ConfirmStep != 1 {
		t.Fatalf("expected active dangerous modal at step 1, got %+v", m.modal)
	}

	// First 'y' -> advances to step 2 (must NOT start processing yet)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	m = next.(Model)
	if m.isProcessing || m.modal.ConfirmStep != 2 {
		t.Fatalf("expected step 2 confirmation before processing, got isProcessing=%v step=%d", m.isProcessing, m.modal.ConfirmStep)
	}

	// Second 'y' -> starts processing
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	m = next.(Model)
	if !m.isProcessing {
		t.Fatalf("expected processing to start after second confirmation")
	}
}

func TestPrunePreservesContainerSelection(t *testing.T) {
	m := NewModel(nil, analyzer.DefaultIdleConfig(), analyzer.DefaultOOMConfig(), true)
	msg := m.loadDataCmd(true)()
	next, _ := m.Update(msg)
	m = next.(Model)

	firstID := m.containers[0].ID
	m.selectedContainers[firstID] = true

	// Simulate prune completion returning a report modal
	next, _ = m.Update(actionDoneMsg{
		actionType: "prune",
		message:    "done",
		showModal:  true,
		modalTitle: "Report",
		modalText:  "Reclaimed 1 GB",
	})
	m = next.(Model)

	if !m.selectedContainers[firstID] {
		t.Errorf("expected container selection to be preserved after disk prune")
	}
}

func TestRenderSafetyOnSmallTerminalAndManyContainers(t *testing.T) {
	containers := make([]analyzer.ContainerMetrics, 40)
	for i := range containers {
		containers[i] = analyzer.ContainerMetrics{
			ID:          fmt.Sprintf("id-%d", i),
			Name:        fmt.Sprintf("сервис-контейнер-%d", i),
			Project:     fmt.Sprintf("proj-%d", i%4),
			Status:      "running",
			CPUPercent:  float64(i),
			MemoryUsage: uint64(i+1) * 10 * 1024 * 1024,
		}
	}

	view := RenderContainersView(containers, map[string]bool{}, 25, 16*1024*1024*1024, 8*1024*1024*1024, "mem", 30, 14)
	if !strings.Contains(view, "▲") || !strings.Contains(view, "▼") {
		t.Errorf("expected viewport scroll indicators for 40 containers on height 14")
	}

	details := formatInspectDetails(docker.ContainerDetails{
		ID:    "short",
		Image: "alpine:latest",
	})
	if !strings.Contains(details, "ID: short") {
		t.Errorf("unexpected inspect formatting for short ID: %s", details)
	}

	tabs := RenderTabs(TabContainers, 5, 1024*1024*1024)
	if !strings.Contains(tabs, "1.0 GB") {
		t.Errorf("expected RenderTabs to display safe reclaimable size, got: %s", tabs)
	}
}
