package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"dockertrim/internal/analyzer"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
)

func (m *Model) applyLoadedContainers(containers []analyzer.ContainerMetrics, hostTotal, hostUsed, dockerVMRAM uint64) {
	m.containers = containers
	m.hostTotalRAM = hostTotal
	m.hostUsedRAM = hostUsed
	m.dockerVMRAM = dockerVMRAM
	m.sortContainers()

	existing := make(map[string]struct{}, len(m.containers))
	for _, c := range m.containers {
		existing[c.ID] = struct{}{}
	}
	for id := range m.selectedContainers {
		if _, ok := existing[id]; !ok {
			delete(m.selectedContainers, id)
		}
	}

	m.clampContainerCursor()
}

func (m *Model) clampContainerCursor() {
	visible := m.filteredContainers()
	if len(visible) == 0 {
		m.containersCursor = 0
	} else if m.containersCursor >= len(visible) {
		m.containersCursor = len(visible) - 1
	}
}

func (m Model) filteredContainers() []analyzer.ContainerMetrics {
	if m.filterMode == FilterAll && strings.TrimSpace(m.searchQuery) == "" {
		return m.containers
	}

	query := strings.ToLower(strings.TrimSpace(m.searchQuery))
	out := make([]analyzer.ContainerMetrics, 0, len(m.containers))
	for _, c := range m.containers {
		switch m.filterMode {
		case FilterRunning:
			if c.Status != "running" {
				continue
			}
		case FilterIdle:
			if !c.IsIdle {
				continue
			}
		case FilterAlerts:
			if !c.IsOOMCritical && !c.IsOOMWarning && !c.IsHostRAMAlert && !c.IsMemoryLeak {
				continue
			}
		}

		if query != "" {
			if !strings.Contains(strings.ToLower(c.Name), query) &&
				!strings.Contains(strings.ToLower(c.Project), query) &&
				!strings.Contains(strings.ToLower(c.Image), query) {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

func (m *Model) sortContainers() {
	switch m.sortBy {
	case "mem":
		sort.SliceStable(m.containers, func(i, j int) bool {
			if m.containers[i].Project != m.containers[j].Project {
				return m.containers[i].Project < m.containers[j].Project
			}
			return m.containers[i].MemoryUsage > m.containers[j].MemoryUsage
		})
	case "cpu":
		sort.SliceStable(m.containers, func(i, j int) bool {
			if m.containers[i].Project != m.containers[j].Project {
				return m.containers[i].Project < m.containers[j].Project
			}
			return m.containers[i].CPUPercent > m.containers[j].CPUPercent
		})
	case "name":
		sort.SliceStable(m.containers, func(i, j int) bool {
			if m.containers[i].Project != m.containers[j].Project {
				return m.containers[i].Project < m.containers[j].Project
			}
			return m.containers[i].Name < m.containers[j].Name
		})
	}
}

func (m Model) handleSearchKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEnter:
		m.searchActive = false
		m.clampContainerCursor()
		return m, nil
	case tea.KeyEsc:
		m.searchActive = false
		m.searchQuery = ""
		m.clampContainerCursor()
		return m, nil
	case tea.KeyBackspace:
		runes := []rune(m.searchQuery)
		if len(runes) > 0 {
			m.searchQuery = string(runes[:len(runes)-1])
		}
		m.clampContainerCursor()
		return m, nil
	case tea.KeyCtrlC:
		m.quitting = true
		return m, tea.Quit
	case tea.KeyRunes:
		m.searchQuery += string(msg.Runes)
		m.clampContainerCursor()
		return m, nil
	case tea.KeySpace:
		m.searchQuery += " "
		m.clampContainerCursor()
		return m, nil
	}
	return m, nil
}

func (m Model) handleContainersKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	visible := m.filteredContainers()

	switch {
	case msg.Type == tea.KeyEsc && (m.searchQuery != "" || m.filterMode != FilterAll):
		m.searchQuery = ""
		m.filterMode = FilterAll
		m.clampContainerCursor()
		m.toastMessage = "Фильтр и поиск сброшены"
		m.toastIsError = false
		return m, nil

	case key.Matches(msg, m.keys.Search):
		m.searchActive = true
		return m, nil

	case key.Matches(msg, m.keys.CycleFilter):
		m.filterMode = (m.filterMode + 1) % 4
		m.clampContainerCursor()
		m.toastMessage = "Фильтр: " + m.filterMode.Label()
		m.toastIsError = false
		return m, nil

	case key.Matches(msg, m.keys.Up):
		if m.containersCursor > 0 {
			m.containersCursor--
		}
		return m, nil

	case key.Matches(msg, m.keys.Down):
		if m.containersCursor < len(visible)-1 {
			m.containersCursor++
		}
		return m, nil

	case key.Matches(msg, m.keys.Select):
		if len(visible) > 0 && m.containersCursor < len(visible) {
			id := visible[m.containersCursor].ID
			if m.selectedContainers[id] {
				delete(m.selectedContainers, id)
			} else {
				m.selectedContainers[id] = true
			}
		}
		return m, nil

	case key.Matches(msg, m.keys.SelectAll):
		if len(visible) == 0 {
			return m, nil
		}
		allSelected := true
		for _, c := range visible {
			if !m.selectedContainers[c.ID] {
				allSelected = false
				break
			}
		}
		if allSelected {
			for _, c := range visible {
				delete(m.selectedContainers, c.ID)
			}
		} else {
			for _, c := range visible {
				m.selectedContainers[c.ID] = true
			}
		}
		return m, nil

	case key.Matches(msg, m.keys.SelectIdle):
		m.selectedContainers = make(map[string]bool)
		idleSelected := 0
		for _, c := range visible {
			if c.IsIdle {
				m.selectedContainers[c.ID] = true
				idleSelected++
			}
		}
		if idleSelected == 0 {
			m.toastMessage = "Простаивающих (IDLE) контейнеров не найдено"
			m.toastIsError = false
		} else {
			m.toastMessage = fmt.Sprintf("Выбрано IDLE контейнеров: %d (нажмите 's' для остановки или 'p' для паузы)", idleSelected)
			m.toastIsError = false
		}
		return m, nil

	case key.Matches(msg, m.keys.SortMem):
		m.sortBy = "mem"
		m.sortContainers()
		return m, nil

	case key.Matches(msg, m.keys.SortCPU):
		m.sortBy = "cpu"
		m.sortContainers()
		return m, nil

	case key.Matches(msg, m.keys.SortName):
		m.sortBy = "name"
		m.sortContainers()
		return m, nil

	case key.Matches(msg, m.keys.Start):
		return m.promptContainerAction("start", "Запустить контейнеры?", false)

	case key.Matches(msg, m.keys.Stop):
		return m.promptContainerAction("stop", "Остановить контейнеры?", false)

	case key.Matches(msg, m.keys.StopProject):
		return m.promptStopComposeProject(visible)

	case key.Matches(msg, m.keys.Pause):
		return m.promptContainerAction("pause", "Поставить на паузу / снять с паузы?", false)

	case key.Matches(msg, m.keys.Restart):
		return m.promptContainerAction("restart", "Перезапустить контейнеры?", false)

	case key.Matches(msg, m.keys.Remove):
		return m.promptContainerAction("remove", "УДАЛИТЬ контейнеры навсегда?", true)

	case key.Matches(msg, m.keys.Ignore):
		return m.ignoreFocusedContainer(visible)

	case key.Matches(msg, m.keys.CleanDisk):
		m.currentTab = TabDisk
		return m.maybeRefreshDiskOnTabSwitch()

	case key.Matches(msg, m.keys.Logs):
		if len(visible) == 0 || m.containersCursor >= len(visible) {
			return m, nil
		}
		c := visible[m.containersCursor]
		m.isProcessing = true
		m.processingTitle = "📋  ЗАГРУЗКА ЛОГОВ КОНТЕЙНЕРА..."
		m.processingMsg = fmt.Sprintf("Получение последних логов для %s...", c.Name)
		return m, tea.Batch(m.loadLogsCmd(c), m.spinner.Tick)

	case key.Matches(msg, m.keys.Inspect):
		if len(visible) == 0 || m.containersCursor >= len(visible) {
			return m, nil
		}
		c := visible[m.containersCursor]
		m.isProcessing = true
		m.processingTitle = "🔍  ИНСПЕКЦИЯ КОНТЕЙНЕРА..."
		m.processingMsg = fmt.Sprintf("Чтение конфигурации контейнера %s...", c.Name)
		return m, tea.Batch(m.loadInspectCmd(c), m.spinner.Tick)
	}

	return m, nil
}

func (m Model) promptStopComposeProject(visible []analyzer.ContainerMetrics) (tea.Model, tea.Cmd) {
	if len(visible) == 0 || m.containersCursor >= len(visible) {
		return m, nil
	}
	project := visible[m.containersCursor].Project
	if project == "" || project == "standalone" {
		m.toastMessage = "Контейнер не принадлежит Docker Compose проекту"
		m.toastIsError = true
		return m, nil
	}

	var ids, names []string
	for _, c := range m.containers {
		if c.Project == project && (c.Status == "running" || c.Status == "paused") {
			ids = append(ids, c.ID)
			names = append(names, c.Name)
		}
	}
	if len(ids) == 0 {
		m.toastMessage = fmt.Sprintf("В проекте '%s' нет запущенных контейнеров", project)
		m.toastIsError = false
		return m, nil
	}

	m.modal = ModalState{
		Active:      true,
		Title:       fmt.Sprintf("Остановить весь проект '%s'?", project),
		Message:     fmt.Sprintf("Будут остановлены все активные контейнеры проекта (%d шт.):", len(ids)),
		ActionType:  "stop",
		TargetIDs:   ids,
		TargetNames: names,
		IsDangerous: false,
		ConfirmStep: 1,
	}
	return m, nil
}

func (m Model) ignoreFocusedContainer(visible []analyzer.ContainerMetrics) (tea.Model, tea.Cmd) {
	if len(visible) == 0 || m.containersCursor >= len(visible) {
		return m, nil
	}
	target := visible[m.containersCursor]

	// Update in-memory ignore list immediately
	already := false
	for _, existing := range m.idleCfg.IgnoredContainers {
		if strings.EqualFold(existing, target.Name) {
			already = true
			break
		}
	}
	if !already {
		m.idleCfg.IgnoredContainers = append(m.idleCfg.IgnoredContainers, target.Name)
	}

	// Re-run idle check on in-memory containers
	now := time.Now()
	for i := range m.containers {
		analyzer.AnalyzeIdle(&m.containers[i], m.idleCfg, now)
	}

	if m.isDemo {
		m.toastMessage = fmt.Sprintf("[DEMO] Контейнер %s добавлен в список исключений Idle", target.Name)
		m.toastIsError = false
		return m, nil
	}

	_, savedPath, err := analyzer.AddIgnoredContainer(m.configPath, target.Name)
	if err != nil {
		m.toastMessage = fmt.Sprintf("Исключен в текущей сессии, но не удалось сохранить %s: %v", savedPath, err)
		m.toastIsError = true
		return m, nil
	}
	m.configPath = savedPath
	m.toastMessage = fmt.Sprintf("Контейнер %s добавлен в игнор (%s)", target.Name, savedPath)
	m.toastIsError = false
	return m, nil
}

func (m Model) promptContainerAction(actionType, title string, dangerous bool) (tea.Model, tea.Cmd) {
	targetIDs, targetNames := m.getTargets()
	if len(targetIDs) == 0 {
		m.toastMessage = "Сначала выберите контейнер (пробел) или наведите курсор!"
		m.toastIsError = true
		return m, nil
	}

	m.modal = ModalState{
		Active:      true,
		Title:       title,
		Message:     fmt.Sprintf("Действие будет применено к %d контейнерам:", len(targetIDs)),
		ActionType:  actionType,
		TargetIDs:   targetIDs,
		TargetNames: targetNames,
		IsDangerous: dangerous,
		ConfirmStep: 1,
	}
	return m, nil
}

func (m Model) getTargets() ([]string, []string) {
	var ids []string
	var names []string
	visible := m.filteredContainers()

	if len(m.selectedContainers) > 0 {
		for _, c := range m.containers {
			if m.selectedContainers[c.ID] {
				ids = append(ids, c.ID)
				names = append(names, c.Name)
			}
		}
	} else if len(visible) > 0 && m.containersCursor < len(visible) {
		c := visible[m.containersCursor]
		ids = append(ids, c.ID)
		names = append(names, c.Name)
	}

	return ids, names
}
