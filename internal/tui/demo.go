package tui

import (
	"fmt"
	"strings"
	"time"

	"dockertrim/internal/analyzer"
	"dockertrim/internal/cli"
	"dockertrim/internal/logger"
)

func buildDemoActionResult(modal ModalState, diskItems []analyzer.ReclaimableItem) actionDoneMsg {
	switch modal.ActionType {
	case "start":
		return actionDoneMsg{
			actionType: "start",
			message:    fmt.Sprintf("[DEMO] Запущено контейнеров: %d", len(modal.TargetIDs)),
			demoTarget: modal.TargetIDs,
		}
	case "stop":
		return actionDoneMsg{
			actionType: "stop",
			message:    fmt.Sprintf("[DEMO] Остановлено контейнеров: %d", len(modal.TargetIDs)),
			demoTarget: modal.TargetIDs,
		}
	case "pause":
		return actionDoneMsg{
			actionType: "pause",
			message:    fmt.Sprintf("[DEMO] Изменен статус паузы для контейнеров: %d", len(modal.TargetIDs)),
			demoTarget: modal.TargetIDs,
		}
	case "restart":
		return actionDoneMsg{
			actionType: "restart",
			message:    fmt.Sprintf("[DEMO] Перезапущено контейнеров: %d", len(modal.TargetIDs)),
			demoTarget: modal.TargetIDs,
		}
	case "remove":
		return actionDoneMsg{
			actionType: "remove",
			message:    fmt.Sprintf("[DEMO] Удалено контейнеров: %d", len(modal.TargetIDs)),
			demoTarget: modal.TargetIDs,
		}
	case "prune":
		targetSet := make(map[string]bool, len(modal.TargetIDs))
		for _, id := range modal.TargetIDs {
			targetSet[id] = true
		}
		var totalReclaimed int64
		var details []string
		for _, it := range diskItems {
			if targetSet[it.ID] {
				totalReclaimed += it.Size
				details = append(details, fmt.Sprintf("✅ %s Освобождено: %s",
					cli.PadRight(cli.Truncate(it.Name, 36), 36), cli.FormatBytesSigned(it.Size)))
			}
		}
		body := strings.Join(details, "\n") +
			fmt.Sprintf("\n\n🎉 Всего фактически освобождено: %s\nЛог операций: %s",
				cli.FormatBytesSigned(totalReclaimed), logger.GetLogPath())
		return actionDoneMsg{
			actionType: "prune",
			message:    fmt.Sprintf("[DEMO] Очистка завершена: освобождено %s", cli.FormatBytesSigned(totalReclaimed)),
			showModal:  true,
			modalTitle: "[ДЕМО] Отчет о результатах очистки диска",
			modalText:  body,
			demoTarget: modal.TargetIDs,
		}
	}
	return actionDoneMsg{actionType: modal.ActionType, message: "[DEMO] Действие выполнено"}
}

// stepDemoTick gently animates memory history on demo containers so sparklines stay alive.
func (m *Model) stepDemoTick() {
	for i := range m.containers {
		c := &m.containers[i]
		if c.Status == "running" && c.IsMemoryLeak && c.MemoryLimit > 0 && c.MemoryUsage < c.MemoryLimit-4*1024*1024 {
			c.MemoryUsage += 2 * 1024 * 1024
			c.MemoryHistory = append(c.MemoryHistory, c.MemoryUsage)
			if len(c.MemoryHistory) > 12 {
				c.MemoryHistory = c.MemoryHistory[len(c.MemoryHistory)-12:]
			}
			analyzer.AnalyzeMemory(c, m.hostTotalRAM, m.oomCfg)
		}
	}
}

func (m *Model) applyDemoMutation(actionType string, targetIDs []string) {
	targetSet := make(map[string]bool, len(targetIDs))
	for _, id := range targetIDs {
		targetSet[id] = true
	}

	switch actionType {
	case "start":
		for i := range m.containers {
			if targetSet[m.containers[i].ID] {
				m.containers[i].Status = "running"
				m.containers[i].State = "Up 1 second"
				m.containers[i].StartedAt = time.Now()
				if m.containers[i].MemoryUsage == 0 {
					m.containers[i].MemoryUsage = 128 * 1024 * 1024
				}
				m.containers[i].IsIdle = false
				analyzer.AnalyzeMemory(&m.containers[i], m.hostTotalRAM, m.oomCfg)
			}
		}
	case "stop":
		for i := range m.containers {
			if targetSet[m.containers[i].ID] {
				m.containers[i].Status = "exited"
				m.containers[i].State = "Exited (0) just now"
				m.containers[i].CPUPercent = 0
				m.containers[i].MemoryUsage = 0
				m.containers[i].IsIdle = false
				m.containers[i].IsMemoryLeak = false
				m.containers[i].IsOOMCritical = false
				m.containers[i].IsOOMWarning = false
				m.containers[i].IsHostRAMAlert = false
			}
		}
	case "pause":
		for i := range m.containers {
			if targetSet[m.containers[i].ID] {
				if m.containers[i].Status == "paused" {
					m.containers[i].Status = "running"
					m.containers[i].State = "Up (resumed)"
				} else if m.containers[i].Status == "running" {
					m.containers[i].Status = "paused"
					m.containers[i].State = "Up (Paused)"
					m.containers[i].CPUPercent = 0
					m.containers[i].IsIdle = false
				}
			}
		}
	case "restart":
		for i := range m.containers {
			if targetSet[m.containers[i].ID] {
				m.containers[i].Status = "running"
				m.containers[i].State = "Up 1 second"
				m.containers[i].StartedAt = time.Now()
				m.containers[i].IsIdle = false
				m.containers[i].IsMemoryLeak = false
			}
		}
	case "remove":
		kept := make([]analyzer.ContainerMetrics, 0, len(m.containers))
		for _, c := range m.containers {
			if !targetSet[c.ID] {
				kept = append(kept, c)
			}
		}
		m.containers = kept
		m.clampContainerCursor()
	case "prune":
		kept := make([]analyzer.ReclaimableItem, 0, len(m.diskSummary.Items))
		var reclaimed int64
		for _, it := range m.diskSummary.Items {
			if targetSet[it.ID] {
				reclaimed += it.Size
			} else {
				kept = append(kept, it)
			}
		}
		newTotal := m.diskSummary.TotalDockerSpace - reclaimed
		if newTotal < 0 {
			newTotal = 0
		}
		m.diskSummary = analyzer.CalculateDiskSummary(kept, newTotal)
		if m.diskCursor >= len(m.diskSummary.Items) && len(m.diskSummary.Items) > 0 {
			m.diskCursor = len(m.diskSummary.Items) - 1
		}
		if len(m.diskSummary.Items) == 0 {
			m.diskCursor = 0
		}
	}
}
