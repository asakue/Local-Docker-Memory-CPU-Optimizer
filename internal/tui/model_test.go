package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"dockertrim/internal/analyzer"
	"dockertrim/internal/docker"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func TestTruncateAndPadRightUTF8(t *testing.T) {
	cyrillic := "контейнер-базы-данных-очень-длинное-имя"
	got := truncate(cyrillic, 10)
	if !utf8.ValidString(got) {
		t.Fatalf("truncate produced invalid UTF-8: %q", got)
	}
	if lipgloss.Width(got) != 10 {
		t.Errorf("expected display width 10, got %d (%q)", lipgloss.Width(got), got)
	}

	padded := padRight("привет", 10)
	if lipgloss.Width(padded) != 10 {
		t.Errorf("expected padded display width 10, got %d", lipgloss.Width(padded))
	}
}

func TestStaleDataLoadedMsgIgnoredAndInitialLoadingFlag(t *testing.T) {
	m := NewModel(nil, analyzer.DefaultIdleConfig(), analyzer.DefaultOOMConfig(), false)
	if !m.isLoadingData || m.loadSeq != 1 {
		t.Fatalf("expected isLoadingData=true and loadSeq=1 on startup, got loading=%v seq=%d", m.isLoadingData, m.loadSeq)
	}

	// Simulate manual refresh incrementing loadSeq to 2
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	m = next.(Model)
	if m.loadSeq != 2 {
		t.Fatalf("expected loadSeq=2 after refresh, got %d", m.loadSeq)
	}

	// Stale seq=1 arrives and MUST be ignored (keeping isLoadingData=true)
	next, _ = m.Update(dataLoadedMsg{
		seq:        1,
		containers: []analyzer.ContainerMetrics{{ID: "stale", Name: "stale"}},
	})
	m = next.(Model)
	if len(m.containers) != 0 || !m.isLoadingData {
		t.Fatalf("stale dataLoadedMsg should have been ignored, got containers=%d loading=%v", len(m.containers), m.isLoadingData)
	}

	// Fresh seq=2 arrives and is applied
	next, _ = m.Update(dataLoadedMsg{
		seq:        2,
		containers: []analyzer.ContainerMetrics{{ID: "fresh", Name: "fresh"}},
	})
	m = next.(Model)
	if len(m.containers) != 1 || m.containers[0].ID != "fresh" || m.isLoadingData {
		t.Fatalf("fresh dataLoadedMsg not applied properly: containers=%v loading=%v", m.containers, m.isLoadingData)
	}
}

func TestDoubleConfirmationForVolumePrune(t *testing.T) {
	m := NewModel(nil, analyzer.DefaultIdleConfig(), analyzer.DefaultOOMConfig(), true)
	msg := m.loadDataCmd(true)()
	next, _ := m.Update(msg)
	m = next.(Model)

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
	// Render step 1 modal
	if rendered := RenderModal(m.modal, 80, 24); !strings.Contains(rendered, "шаг 1/2") {
		t.Errorf("expected step 1/2 label in dangerous prune modal")
	}

	// First 'y' -> advances to step 2 (must NOT start processing yet)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	m = next.(Model)
	if m.isProcessing || m.modal.ConfirmStep != 2 {
		t.Fatalf("expected step 2 confirmation before processing, got isProcessing=%v step=%d", m.isProcessing, m.modal.ConfirmStep)
	}
	if rendered := RenderModal(m.modal, 80, 24); !strings.Contains(rendered, "ШАГ 2/2") {
		t.Errorf("expected ШАГ 2/2 warning in step 2 modal")
	}

	// Second 'y' -> starts processing
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	m = next.(Model)
	if !m.isProcessing {
		t.Fatalf("expected processing to start after second confirmation")
	}
}

func TestPrunePreservesContainerSelectionAndDemoMutations(t *testing.T) {
	m := NewModel(nil, analyzer.DefaultIdleConfig(), analyzer.DefaultOOMConfig(), true)
	msg := m.loadDataCmd(true)()
	next, _ := m.Update(msg)
	m = next.(Model)

	initialCount := len(m.containers)
	firstID := m.containers[0].ID
	m.selectedContainers[firstID] = true

	// Prune must preserve container selection
	next, _ = m.Update(actionDoneMsg{
		actionType: "prune",
		message:    "done",
		showModal:  true,
		modalTitle: "Report",
		modalText:  "Reclaimed 1 GB",
		demoTarget: []string{"build_cache"},
	})
	m = next.(Model)
	if !m.selectedContainers[firstID] {
		t.Errorf("expected container selection to be preserved after disk prune")
	}

	// Demo stop & remove mutations update in-memory slice
	m.applyDemoMutation("stop", []string{firstID})
	if m.containers[0].Status != "exited" {
		t.Errorf("expected first container exited after demo stop, got %s", m.containers[0].Status)
	}
	m.applyDemoMutation("remove", []string{firstID})
	if len(m.containers) != initialCount-1 {
		t.Errorf("expected container count %d after demo remove, got %d", initialCount-1, len(m.containers))
	}
}

func TestRunBatchContainerActionCountsErrors(t *testing.T) {
	ok, errs := runBatchContainerAction(context.Background(), []string{"a", "b", "c"}, func(_ context.Context, id string) error {
		if id == "b" {
			return errors.New("boom")
		}
		return nil
	})
	if ok != 2 || errs != 1 {
		t.Errorf("expected ok=2 errs=1, got ok=%d errs=%d", ok, errs)
	}
}

func TestRenderSafetyViewsAndModals(t *testing.T) {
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

	view := RenderContainersView(containers, map[string]bool{"id-25": true}, 25, 16*1024*1024*1024, 8*1024*1024*1024, "mem", 30, 14)
	if !strings.Contains(view, "▲") || !strings.Contains(view, "▼") {
		t.Errorf("expected viewport scroll indicators for 40 containers on height 14")
	}

	disk := analyzer.CalculateDiskSummary([]analyzer.ReclaimableItem{
		{ID: "bc", Name: "Build Cache", Category: "Build Cache", Size: 1024 * 1024, Description: "cache"},
		{ID: "vol", Name: "Unused Volumes", Category: "Unused Volumes", Size: 2048 * 1024, Description: "vols"},
	}, 5*1024*1024)
	diskView := RenderDiskView(disk, 0, 80)
	if !strings.Contains(diskView, "Build Cache") || !strings.Contains(diskView, "Unused Volumes") {
		t.Errorf("unexpected RenderDiskView output: %s", diskView)
	}

	procView := RenderProcessingModal("⠋", "Заголовок", "Идет работа...", 80, 24)
	if !strings.Contains(procView, "Заголовок") || !strings.Contains(procView, "Идет работа...") {
		t.Errorf("unexpected RenderProcessingModal output: %s", procView)
	}

	viewerModal := ModalState{
		Active:     true,
		IsViewer:   true,
		Title:      "Logs",
		ViewText:   strings.Repeat("line\n", 50),
		ViewScroll: 5,
	}
	if rendered := RenderModal(viewerModal, 80, 20); !strings.Contains(rendered, "Строки") {
		t.Errorf("expected scroll indicator in viewer modal")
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

func TestSearchFilterSelectIdleStartProjectAndIgnore(t *testing.T) {
	m := NewModel(nil, analyzer.DefaultIdleConfig(), analyzer.DefaultOOMConfig(), true)
	msg := m.loadDataCmd(true)()
	next, _ := m.Update(msg)
	m = next.(Model)

	// Select all Idle via 'I'
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'I'}})
	m = next.(Model)
	if len(m.selectedContainers) != 2 {
		t.Fatalf("expected 2 idle containers selected by 'I', got %d", len(m.selectedContainers))
	}

	// Cycle filter via 'f': All -> Running -> Idle
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	m = next.(Model)
	if m.filterMode != FilterRunning {
		t.Errorf("expected FilterRunning, got %v", m.filterMode)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	m = next.(Model)
	if m.filterMode != FilterIdle || len(m.filteredContainers()) != 2 {
		t.Errorf("expected FilterIdle with 2 containers, got mode=%v count=%d", m.filterMode, len(m.filteredContainers()))
	}

	// Esc resets filter
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(Model)
	if m.filterMode != FilterAll {
		t.Errorf("expected FilterAll after Esc, got %v", m.filterMode)
	}

	// Live search '/'
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	m = next.(Model)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("redis")})
	m = next.(Model)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if m.searchActive || m.searchQuery != "redis" || len(m.filteredContainers()) != 1 {
		t.Fatalf("expected 1 container matching 'redis', got active=%v query=%q count=%d", m.searchActive, m.searchQuery, len(m.filteredContainers()))
	}

	// Ignore focused container 'g' -> no longer idle!
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	m = next.(Model)
	if m.filteredContainers()[0].IsIdle {
		t.Errorf("expected ignored container to no longer be marked Idle")
	}

	// Stop Compose project 'P' opens modal for project containers
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'P'}})
	m = next.(Model)
	if !m.modal.Active || m.modal.ActionType != "stop" || len(m.modal.TargetIDs) < 2 {
		t.Errorf("expected Compose project stop modal, got %+v", m.modal)
	}

	// Full-screen overlay View() shows modal directly without table pushing it off-screen
	view := m.View()
	if !strings.Contains(view, "Остановить весь проект") {
		t.Errorf("expected modal overlay in View(), got: %s", view)
	}

	// Demo 'start' mutation wakes up exited container
	m.modal.Active = false
	m.applyDemoMutation("start", []string{"f6a1b2c3d4e5"})
	foundRunning := false
	for _, c := range m.containers {
		if c.ID == "f6a1b2c3d4e5" && c.Status == "running" {
			foundRunning = true
		}
	}
	if !foundRunning {
		t.Errorf("expected exited demo container to become running after start mutation")
	}
}
