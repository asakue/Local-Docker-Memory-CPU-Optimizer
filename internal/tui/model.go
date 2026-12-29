package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"dockertrim/internal/analyzer"
	"dockertrim/internal/cli"
	"dockertrim/internal/docker"
	"dockertrim/internal/logger"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/shirou/gopsutil/v3/mem"
)

const (
	diskRefreshInterval = 30 * time.Second
	maxActionWorkers    = 4
)

// Messages
type tickMsg time.Time

type dataLoadedMsg struct {
	seq          uint64
	containers   []analyzer.ContainerMetrics
	disk         analyzer.DiskAuditSummary
	diskIncluded bool
	hostTotal    uint64
	hostUsed     uint64
	err          error
}

type actionDoneMsg struct {
	actionType  string
	message     string
	isError     bool
	showModal   bool
	modalTitle  string
	modalText   string
	refreshDisk bool
	demoTarget  []string
}

type viewerLoadedMsg struct {
	title string
	text  string
}

// Model is the main Bubble Tea state.
type Model struct {
	dockerSvc          *docker.DockerService
	keys               KeyMap
	currentTab         ActiveTab
	containers         []analyzer.ContainerMetrics
	diskSummary        analyzer.DiskAuditSummary
	selectedContainers map[string]bool
	containersCursor   int
	diskCursor         int
	sortBy             string // "mem", "cpu", "name"
	hostTotalRAM       uint64
	hostUsedRAM        uint64
	modal              ModalState
	toastMessage       string
	toastIsError       bool
	idleCfg            analyzer.IdleConfig
	oomCfg             analyzer.OOMConfig
	width              int
	height             int
	quitting           bool
	isDemo             bool
	demoInitialized    bool
	spinner            spinner.Model
	isProcessing       bool
	processingTitle    string
	processingMsg      string
	isLoadingData      bool
	loadSeq            uint64
	lastDiskAudit      time.Time
}

// NewModel creates a new TUI model instance.
func NewModel(dockerSvc *docker.DockerService, idleCfg analyzer.IdleConfig, oomCfg analyzer.OOMConfig, isDemo bool) Model {
	sp := spinner.New()
	sp.Spinner = spinner.MiniDot
	sp.Style = lipgloss.NewStyle().Foreground(ColorPrimary).Bold(true)

	return Model{
		dockerSvc:          dockerSvc,
		keys:               DefaultKeyMap(),
		currentTab:         TabContainers,
		selectedContainers: make(map[string]bool),
		sortBy:             "mem",
		idleCfg:            idleCfg,
		oomCfg:             oomCfg,
		width:              100,
		height:             30,
		isDemo:             isDemo,
		spinner:            sp,
		isLoadingData:      true,
		loadSeq:            1,
	}
}

func tickCmd() tea.Cmd {
	return tea.Tick(2*time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

// Init starts the periodic ticker and loads initial data (including disk audit).
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.loadDataCmd(true), tickCmd())
}

func (m Model) loadDataCmd(includeDisk bool) tea.Cmd {
	seq := m.loadSeq
	isDemo := m.isDemo
	svc := m.dockerSvc
	idleCfg := m.idleCfg
	oomCfg := m.oomCfg

	return func() tea.Msg {
		var hostTotal, hostUsed uint64
		if v, err := mem.VirtualMemory(); err == nil {
			hostTotal = v.Total
			hostUsed = v.Used
		} else {
			hostTotal = 16 * 1024 * 1024 * 1024
			hostUsed = 8 * 1024 * 1024 * 1024
		}

		if isDemo || svc == nil {
			containers, disk := docker.GenerateMockData(idleCfg, oomCfg, hostTotal)
			return dataLoadedMsg{
				seq:          seq,
				containers:   containers,
				disk:         disk,
				diskIncluded: true,
				hostTotal:    hostTotal,
				hostUsed:     hostUsed,
			}
		}

		timeout := 6 * time.Second
		if includeDisk {
			timeout = 12 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		containers, err := svc.ListContainers(ctx)
		if err != nil {
			return dataLoadedMsg{seq: seq, err: err}
		}

		containers = svc.EnrichContainerMetrics(ctx, containers, hostTotal)
		now := time.Now()
		for i := range containers {
			analyzer.AnalyzeIdle(&containers[i], idleCfg, now)
			analyzer.AnalyzeMemory(&containers[i], hostTotal, oomCfg)
		}

		if !includeDisk {
			return dataLoadedMsg{
				seq:          seq,
				containers:   containers,
				diskIncluded: false,
				hostTotal:    hostTotal,
				hostUsed:     hostUsed,
			}
		}

		disk, err := svc.AuditDiskSpace(ctx)
		if err != nil {
			return dataLoadedMsg{
				seq:          seq,
				containers:   containers,
				diskIncluded: false,
				hostTotal:    hostTotal,
				hostUsed:     hostUsed,
				err:          err,
			}
		}

		return dataLoadedMsg{
			seq:          seq,
			containers:   containers,
			disk:         disk,
			diskIncluded: true,
			hostTotal:    hostTotal,
			hostUsed:     hostUsed,
		}
	}
}

func (m Model) loadLogsCmd(c analyzer.ContainerMetrics) tea.Cmd {
	isDemo := m.isDemo
	svc := m.dockerSvc
	return func() tea.Msg {
		var logs string
		if isDemo || svc == nil {
			logs = docker.GenerateMockLogs(c.Name)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var err error
			logs, err = svc.FetchContainerLogs(ctx, c.ID, 100)
			if err != nil {
				logs = "Ошибка чтения логов: " + err.Error()
			}
		}
		return viewerLoadedMsg{
			title: "Последние логи: " + c.Name,
			text:  logs,
		}
	}
}

func (m Model) loadInspectCmd(c analyzer.ContainerMetrics) tea.Cmd {
	isDemo := m.isDemo
	svc := m.dockerSvc
	return func() tea.Msg {
		var detailsText string
		if isDemo || svc == nil {
			d := docker.GenerateMockInspect(c)
			detailsText = formatInspectDetails(d)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			d, err := svc.InspectContainerDetails(ctx, c.ID)
			if err != nil {
				detailsText = "Ошибка инспекции: " + err.Error()
			} else {
				detailsText = formatInspectDetails(d)
			}
		}
		return viewerLoadedMsg{
			title: "Инспекция контейнера: " + c.Name,
			text:  detailsText,
		}
	}
}

// Update handles incoming messages and user input.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tickMsg:
		if !m.modal.Active && !m.isProcessing && !m.isLoadingData {
			if m.isDemo && m.demoInitialized {
				// Keep interactive demo mutations intact between ticks
				return m, tickCmd()
			}
			m.isLoadingData = true
			m.loadSeq++
			needDisk := m.lastDiskAudit.IsZero() || (m.currentTab == TabDisk && time.Since(m.lastDiskAudit) >= diskRefreshInterval)
			return m, tea.Batch(m.loadDataCmd(needDisk), tickCmd())
		}
		return m, tickCmd()

	case spinner.TickMsg:
		if m.isProcessing {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}
		return m, nil

	case viewerLoadedMsg:
		m.isProcessing = false
		m.modal = ModalState{
			Active:     true,
			IsViewer:   true,
			Title:      msg.title,
			ViewText:   msg.text,
			ViewScroll: 0,
		}
		return m, nil

	case dataLoadedMsg:
		// Ignore stale responses superseded by a newer refresh
		if msg.seq != 0 && msg.seq < m.loadSeq {
			return m, nil
		}
		m.isLoadingData = false
		if msg.err != nil {
			m.toastMessage = "Ошибка подключения к Docker: " + msg.err.Error()
			m.toastIsError = true
			// Still apply containers if they were fetched before a disk audit error
			if len(msg.containers) > 0 {
				m.applyLoadedContainers(msg.containers, msg.hostTotal, msg.hostUsed)
			}
			return m, nil
		}

		if m.isDemo {
			m.demoInitialized = true
		}

		m.applyLoadedContainers(msg.containers, msg.hostTotal, msg.hostUsed)

		if msg.diskIncluded {
			m.lastDiskAudit = time.Now()
			// Preserve existing selected state for disk items
			if len(m.diskSummary.Items) > 0 {
				oldSelected := make(map[string]bool, len(m.diskSummary.Items))
				for _, it := range m.diskSummary.Items {
					oldSelected[it.ID] = it.Selected
				}
				for i := range msg.disk.Items {
					if sel, ok := oldSelected[msg.disk.Items[i].ID]; ok {
						msg.disk.Items[i].Selected = sel
					}
				}
			}
			m.diskSummary = msg.disk
			if m.diskCursor >= len(m.diskSummary.Items) && len(m.diskSummary.Items) > 0 {
				m.diskCursor = len(m.diskSummary.Items) - 1
			}
			if len(m.diskSummary.Items) == 0 {
				m.diskCursor = 0
			}
		}

		return m, nil

	case actionDoneMsg:
		m.isProcessing = false
		m.toastMessage = msg.message
		m.toastIsError = msg.isError

		if m.isDemo {
			m.applyDemoMutation(msg.actionType, msg.demoTarget)
		}

		if msg.showModal {
			m.modal = ModalState{
				Active:     true,
				IsViewer:   true,
				Title:      msg.modalTitle,
				ViewText:   msg.modalText,
				ViewScroll: 0,
			}
		} else {
			m.modal.Active = false
		}

		// Clear container selection only for non-prune container actions that succeeded
		if !msg.isError && msg.actionType != "prune" {
			m.selectedContainers = make(map[string]bool)
		}

		if m.isDemo {
			return m, nil
		}

		m.isLoadingData = true
		m.loadSeq++
		return m, m.loadDataCmd(msg.refreshDisk)

	case tea.KeyMsg:
		// If an operation is currently processing, ignore all keys except quit
		if m.isProcessing {
			if key.Matches(msg, m.keys.Quit) {
				m.quitting = true
				return m, tea.Quit
			}
			return m, nil
		}

		// Modal Key Handling
		if m.modal.Active {
			if m.modal.IsViewer {
				lines := strings.Split(m.modal.ViewText, "\n")
				maxVisible := max(6, m.height-14)
				maxScroll := max(0, len(lines)-maxVisible)

				switch {
				case key.Matches(msg, m.keys.Up):
					if m.modal.ViewScroll > 0 {
						m.modal.ViewScroll--
					}
					return m, nil
				case key.Matches(msg, m.keys.Down):
					if m.modal.ViewScroll < maxScroll {
						m.modal.ViewScroll++
					}
					return m, nil
				case msg.String() == "pgup":
					m.modal.ViewScroll = max(0, m.modal.ViewScroll-maxVisible)
					return m, nil
				case msg.String() == "pgdown" || msg.String() == " ":
					m.modal.ViewScroll = min(maxScroll, m.modal.ViewScroll+maxVisible)
					return m, nil
				case key.Matches(msg, m.keys.Cancel), key.Matches(msg, m.keys.Confirm), key.Matches(msg, m.keys.Quit):
					m.modal.Active = false
					return m, nil
				default:
					return m, nil
				}
			}

			switch {
			case key.Matches(msg, m.keys.Confirm):
				// Enforce double confirmation for dangerous volume prune
				if m.modal.IsDangerous && m.modal.ActionType == "prune" && m.modal.ConfirmStep < 2 {
					m.modal.ConfirmStep = 2
					return m, nil
				}

				m.isProcessing = true
				if m.modal.ActionType == "prune" {
					m.processingTitle = "🧹  ВЫПОЛНЯЕТСЯ ОЧИСТКА DOCKER..."
					m.processingMsg = "Очистка кэша сборок и неиспользуемых слоев Docker..."
				} else {
					m.processingTitle = "⚙️  УПРАВЛЕНИЕ КОНТЕЙНЕРАМИ..."
					m.processingMsg = "Выполняется действие над выбранными контейнерами..."
				}
				return m, tea.Batch(m.executeModalActionCmd(), m.spinner.Tick)
			case key.Matches(msg, m.keys.Cancel):
				m.modal.Active = false
				return m, nil
			default:
				return m, nil
			}
		}

		// Global Key Handling
		switch {
		case key.Matches(msg, m.keys.Quit):
			m.quitting = true
			return m, tea.Quit

		case key.Matches(msg, m.keys.Tab):
			if m.currentTab == TabContainers {
				m.currentTab = TabDisk
				return m.maybeRefreshDiskOnTabSwitch()
			}
			m.currentTab = TabContainers
			return m, nil

		case key.Matches(msg, m.keys.Tab1):
			m.currentTab = TabContainers
			return m, nil

		case key.Matches(msg, m.keys.Tab2):
			m.currentTab = TabDisk
			return m.maybeRefreshDiskOnTabSwitch()

		case key.Matches(msg, m.keys.Refresh):
			m.toastMessage = "Обновление данных..."
			m.toastIsError = false
			m.isLoadingData = true
			m.loadSeq++
			return m, m.loadDataCmd(true)
		}

		// Tab-Specific Key Handling
		if m.currentTab == TabContainers {
			return m.handleContainersKeys(msg)
		}
		return m.handleDiskKeys(msg)
	}

	return m, nil
}

func (m Model) maybeRefreshDiskOnTabSwitch() (tea.Model, tea.Cmd) {
	if !m.isDemo && !m.isLoadingData && (m.lastDiskAudit.IsZero() || time.Since(m.lastDiskAudit) >= diskRefreshInterval) {
		m.isLoadingData = true
		m.loadSeq++
		return m, m.loadDataCmd(true)
	}
	return m, nil
}

func (m *Model) applyLoadedContainers(containers []analyzer.ContainerMetrics, hostTotal, hostUsed uint64) {
	m.containers = containers
	m.hostTotalRAM = hostTotal
	m.hostUsedRAM = hostUsed
	m.sortContainers()

	// Prune stale IDs from selectedContainers
	existing := make(map[string]struct{}, len(m.containers))
	for _, c := range m.containers {
		existing[c.ID] = struct{}{}
	}
	for id := range m.selectedContainers {
		if _, ok := existing[id]; !ok {
			delete(m.selectedContainers, id)
		}
	}

	// Adjust cursor safely
	if len(m.containers) == 0 {
		m.containersCursor = 0
	} else if m.containersCursor >= len(m.containers) {
		m.containersCursor = len(m.containers) - 1
	}
}

func (m *Model) applyDemoMutation(actionType string, targetIDs []string) {
	targetSet := make(map[string]bool, len(targetIDs))
	for _, id := range targetIDs {
		targetSet[id] = true
	}

	switch actionType {
	case "stop":
		for i := range m.containers {
			if targetSet[m.containers[i].ID] {
				m.containers[i].Status = "exited"
				m.containers[i].State = "Exited (0) just now"
				m.containers[i].CPUPercent = 0
				m.containers[i].MemoryUsage = 0
				m.containers[i].IsIdle = false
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
		if m.containersCursor >= len(m.containers) && len(m.containers) > 0 {
			m.containersCursor = len(m.containers) - 1
		}
		if len(m.containers) == 0 {
			m.containersCursor = 0
		}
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

func (m Model) handleContainersKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Up):
		if m.containersCursor > 0 {
			m.containersCursor--
		}
		return m, nil

	case key.Matches(msg, m.keys.Down):
		if m.containersCursor < len(m.containers)-1 {
			m.containersCursor++
		}
		return m, nil

	case key.Matches(msg, m.keys.Select):
		if len(m.containers) > 0 && m.containersCursor < len(m.containers) {
			id := m.containers[m.containersCursor].ID
			if m.selectedContainers[id] {
				delete(m.selectedContainers, id)
			} else {
				m.selectedContainers[id] = true
			}
		}
		return m, nil

	case key.Matches(msg, m.keys.SelectAll):
		if len(m.containers) > 0 && len(m.selectedContainers) == len(m.containers) {
			m.selectedContainers = make(map[string]bool)
		} else {
			for _, c := range m.containers {
				m.selectedContainers[c.ID] = true
			}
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

	case key.Matches(msg, m.keys.Stop):
		return m.promptContainerAction("stop", "Остановить контейнеры?", false)

	case key.Matches(msg, m.keys.Pause):
		return m.promptContainerAction("pause", "Поставить на паузу / снять с паузы?", false)

	case key.Matches(msg, m.keys.Restart):
		return m.promptContainerAction("restart", "Перезапустить контейнеры?", false)

	case key.Matches(msg, m.keys.Remove):
		return m.promptContainerAction("remove", "УДАЛИТЬ контейнеры навсегда?", true)

	case key.Matches(msg, m.keys.CleanDisk):
		m.currentTab = TabDisk
		return m.maybeRefreshDiskOnTabSwitch()

	case key.Matches(msg, m.keys.Logs):
		if len(m.containers) == 0 || m.containersCursor >= len(m.containers) {
			return m, nil
		}
		c := m.containers[m.containersCursor]
		m.isProcessing = true
		m.processingTitle = "📋  ЗАГРУЗКА ЛОГОВ КОНТЕЙНЕРА..."
		m.processingMsg = fmt.Sprintf("Получение последних логов для %s...", c.Name)
		return m, tea.Batch(m.loadLogsCmd(c), m.spinner.Tick)

	case key.Matches(msg, m.keys.Inspect):
		if len(m.containers) == 0 || m.containersCursor >= len(m.containers) {
			return m, nil
		}
		c := m.containers[m.containersCursor]
		m.isProcessing = true
		m.processingTitle = "🔍  ИНСПЕКЦИЯ КОНТЕЙНЕРА..."
		m.processingMsg = fmt.Sprintf("Чтение конфигурации контейнера %s...", c.Name)
		return m, tea.Batch(m.loadInspectCmd(c), m.spinner.Tick)
	}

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

	if len(m.selectedContainers) > 0 {
		for _, c := range m.containers {
			if m.selectedContainers[c.ID] {
				ids = append(ids, c.ID)
				names = append(names, c.Name)
			}
		}
	} else if len(m.containers) > 0 && m.containersCursor < len(m.containers) {
		c := m.containers[m.containersCursor]
		ids = append(ids, c.ID)
		names = append(names, c.Name)
	}

	return ids, names
}

func (m Model) handleDiskKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Up):
		if m.diskCursor > 0 {
			m.diskCursor--
		}
		return m, nil

	case key.Matches(msg, m.keys.Down):
		if m.diskCursor < len(m.diskSummary.Items)-1 {
			m.diskCursor++
		}
		return m, nil

	case key.Matches(msg, m.keys.Select):
		if len(m.diskSummary.Items) > 0 && m.diskCursor < len(m.diskSummary.Items) {
			m.diskSummary.Items[m.diskCursor].Selected = !m.diskSummary.Items[m.diskCursor].Selected
		}
		return m, nil

	case key.Matches(msg, m.keys.Confirm):
		var targetIDs, targetNames []string
		hasVolumes := false
		var totalBytes int64

		for _, it := range m.diskSummary.Items {
			if it.Selected {
				targetIDs = append(targetIDs, it.ID)
				targetNames = append(targetNames, fmt.Sprintf("%s (%s)", it.Name, cli.FormatBytesSigned(it.Size)))
				if it.Size > 0 {
					totalBytes += it.Size
				}
				if it.Risk == analyzer.RiskDangerous {
					hasVolumes = true
				}
			}
		}

		if len(targetIDs) == 0 {
			m.toastMessage = "Выберите хотя бы одну категорию (пробел) для очистки!"
			m.toastIsError = true
			return m, nil
		}

		title := fmt.Sprintf("Очистить выбранные категории и освободить ~%s?", cli.FormatBytesSigned(totalBytes))
		msgText := "Выбранные элементы будут удалены из кэша/хранилища Docker:"
		if hasVolumes {
			msgText += "\n⚠️ ВНИМАНИЕ: Выбран пункт с ТОМАМИ (Volumes). Потребуется двойное подтверждение!"
		}

		m.modal = ModalState{
			Active:      true,
			Title:       title,
			Message:     msgText,
			ActionType:  "prune",
			TargetIDs:   targetIDs,
			TargetNames: targetNames,
			IsDangerous: hasVolumes,
			ConfirmStep: 1,
		}
		return m, nil
	}

	return m, nil
}

func runBatchContainerAction(ctx context.Context, ids []string, fn func(context.Context, string) error) (int, int) {
	sem := make(chan struct{}, maxActionWorkers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	successCount := 0
	errCount := 0

	for _, id := range ids {
		wg.Add(1)
		go func(cid string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			err := fn(ctx, cid)
			mu.Lock()
			if err == nil {
				successCount++
			} else {
				errCount++
			}
			mu.Unlock()
		}(id)
	}
	wg.Wait()
	return successCount, errCount
}

func (m Model) executeModalActionCmd() tea.Cmd {
	modal := m.modal
	isDemo := m.isDemo
	svc := m.dockerSvc
	diskItems := append([]analyzer.ReclaimableItem(nil), m.diskSummary.Items...)

	return func() tea.Msg {
		if isDemo {
			time.Sleep(600 * time.Millisecond)
			switch modal.ActionType {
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
						details = append(details, fmt.Sprintf("✅ %s Освобождено: %s", cli.PadRight(cli.Truncate(it.Name, 36), 36), cli.FormatBytesSigned(it.Size)))
					}
				}
				body := strings.Join(details, "\n") +
					fmt.Sprintf("\n\n🎉 Всего фактически освобождено: %s\nЛог операций: %s", cli.FormatBytesSigned(totalReclaimed), logger.GetLogPath())
				return actionDoneMsg{
					actionType: "prune",
					message:    fmt.Sprintf("[DEMO] Очистка завершена: освобождено %s", cli.FormatBytesSigned(totalReclaimed)),
					showModal:  true,
					modalTitle: "[ДЕМО] Отчет о результатах очистки диска",
					modalText:  body,
					demoTarget: modal.TargetIDs,
				}
			}
		}

		if svc == nil {
			return actionDoneMsg{
				actionType: modal.ActionType,
				message:    "Docker клиент не инициализирован",
				isError:    true,
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()

		switch modal.ActionType {
		case "stop":
			okCount, errCount := runBatchContainerAction(ctx, modal.TargetIDs, svc.StopContainer)
			return actionDoneMsg{
				actionType:  "stop",
				message:     formatBatchResult("Остановлено контейнеров", okCount, len(modal.TargetIDs), errCount),
				isError:     okCount == 0 && len(modal.TargetIDs) > 0,
				refreshDisk: false,
			}

		case "pause":
			okCount, errCount := runBatchContainerAction(ctx, modal.TargetIDs, svc.PauseContainer)
			return actionDoneMsg{
				actionType:  "pause",
				message:     formatBatchResult("Пауза/возобновление выполнено для", okCount, len(modal.TargetIDs), errCount),
				isError:     okCount == 0 && len(modal.TargetIDs) > 0,
				refreshDisk: false,
			}

		case "restart":
			okCount, errCount := runBatchContainerAction(ctx, modal.TargetIDs, svc.RestartContainer)
			return actionDoneMsg{
				actionType:  "restart",
				message:     formatBatchResult("Перезапущено контейнеров", okCount, len(modal.TargetIDs), errCount),
				isError:     okCount == 0 && len(modal.TargetIDs) > 0,
				refreshDisk: false,
			}

		case "remove":
			okCount, errCount := runBatchContainerAction(ctx, modal.TargetIDs, svc.RemoveContainer)
			return actionDoneMsg{
				actionType:  "remove",
				message:     formatBatchResult("Удалено контейнеров", okCount, len(modal.TargetIDs), errCount),
				isError:     okCount == 0 && len(modal.TargetIDs) > 0,
				refreshDisk: true,
			}

		case "prune":
			var totalReclaimed uint64
			var details []string
			var errCount int

			for _, catID := range modal.TargetIDs {
				logger.Info("User confirmed prune for category: %s", catID)
				report, err := svc.PruneCategory(ctx, catID)
				if err == nil {
					totalReclaimed += report.SpaceReclaimed
					details = append(details, fmt.Sprintf("✅ %s Освобождено: %s (удалено объектов: %d)",
						cli.PadRight(report.Category, 25), cli.FormatBytes(report.SpaceReclaimed), report.ItemsDeleted))
				} else {
					errCount++
					logger.Error("Prune category %s error: %v", catID, err)
					details = append(details, fmt.Sprintf("❌ %s Ошибка: %v", cli.PadRight(catID, 25), err))
				}
			}

			summaryLine := fmt.Sprintf("\n🎉 Всего фактически освобождено: %s\nЖурнал операций сохранен в %s",
				cli.FormatBytes(totalReclaimed), logger.GetLogPath())

			modalBody := strings.Join(details, "\n") + summaryLine

			msgText := fmt.Sprintf("Очистка завершена: освобождено %s", cli.FormatBytes(totalReclaimed))
			if errCount > 0 {
				msgText = fmt.Sprintf("Очистка завершена с предупреждениями (ошибок: %d, см. dockertrim.log)", errCount)
			}

			return actionDoneMsg{
				actionType:  "prune",
				message:     msgText,
				isError:     errCount > 0 && totalReclaimed == 0,
				showModal:   true,
				modalTitle:  "Отчет о результатах очистки диска",
				modalText:   modalBody,
				refreshDisk: true,
			}
		}

		return actionDoneMsg{actionType: modal.ActionType, message: "Действие выполнено"}
	}
}

func formatBatchResult(prefix string, okCount, total, errCount int) string {
	if errCount == 0 {
		return fmt.Sprintf("%s: %d из %d", prefix, okCount, total)
	}
	return fmt.Sprintf("%s: %d из %d (ошибок: %d, см. dockertrim.log)", prefix, okCount, total, errCount)
}

// View renders the complete UI screen.
func (m Model) View() string {
	if m.quitting {
		return "До свидания! Ресурсная гигиена Docker сохранена. 🐳\n"
	}

	// 1. Navigation Tabs
	tabs := RenderTabs(m.currentTab, len(m.containers), m.diskSummary.SafeReclaimable)

	// 2. Active Tab Content
	var content string
	if m.currentTab == TabContainers {
		content = RenderContainersView(
			m.containers,
			m.selectedContainers,
			m.containersCursor,
			m.hostTotalRAM,
			m.hostUsedRAM,
			m.sortBy,
			m.width,
			m.height,
		)
	} else {
		content = RenderDiskView(
			m.diskSummary,
			m.diskCursor,
			m.width,
		)
	}

	// 3. Toast Notifications
	var toast string
	if m.toastMessage != "" {
		if m.toastIsError {
			toast = "\n" + ErrorToast.Render("❌ "+m.toastMessage)
		} else {
			toast = "\n" + SuccessToast.Render("✨ "+m.toastMessage)
		}
	}

	// 4. Modal or Processing Overlay
	if m.isProcessing {
		procOverlay := RenderProcessingModal(m.spinner.View(), m.processingTitle, m.processingMsg, m.width)
		content = lipgloss.JoinVertical(lipgloss.Center, content, "\n", procOverlay)
	} else if m.modal.Active {
		modalOverlay := RenderModal(m.modal, m.width, m.height)
		content = lipgloss.JoinVertical(lipgloss.Center, content, "\n", modalOverlay)
	}

	// 5. Contextual Footer
	var footerText string
	if m.currentTab == TabContainers {
		selCount := len(m.selectedContainers)
		selInfo := ""
		if selCount > 0 {
			selInfo = fmt.Sprintf(" | Выбрано: %d", selCount)
		}
		footerText = fmt.Sprintf(
			"Навигация: %s %s │ Выбор: %s %s%s │ Действия: %s %s %s %s │ Просмотр: %s %s │ Сорт: %s %s %s │ %s %s",
			KeyStyle.Render("↑/↓/j/k"), KeyStyle.Render("Tab"),
			KeyStyle.Render("Space/v"), KeyStyle.Render("a(все)"), selInfo,
			KeyStyle.Render("s(stop)"), KeyStyle.Render("p(pause)"), KeyStyle.Render("r(restart)"), KeyStyle.Render("x(remove)"),
			KeyStyle.Render("l(логи)"), KeyStyle.Render("i(инфо)"),
			KeyStyle.Render("m(RAM)"), KeyStyle.Render("u(CPU)"), KeyStyle.Render("n(Имя)"),
			KeyStyle.Render("R(обн)"), KeyStyle.Render("q(выход)"),
		)
	} else {
		footerText = fmt.Sprintf(
			"Навигация: %s %s │ Чекбокс: %s │ Очистка: %s │ %s %s",
			KeyStyle.Render("↑/↓"), KeyStyle.Render("Tab"),
			KeyStyle.Render("Space"),
			KeyStyle.Render("Enter(начать prune)"),
			KeyStyle.Render("R(обн)"),
			KeyStyle.Render("q(выход)"),
		)
	}
	footer := FooterStyle.Render(footerText)

	return lipgloss.JoinVertical(lipgloss.Left, tabs, "", content, toast, footer)
}

func formatInspectDetails(d docker.ContainerDetails) string {
	portsStr := "(нет привязанных портов)"
	if len(d.Ports) > 0 {
		portsStr = strings.Join(d.Ports, ", ")
	}

	mountsStr := "(нет смонтированных томов)"
	if len(d.Mounts) > 0 {
		mountsStr = strings.Join(d.Mounts, "\n  ")
	}

	envStr := "(переменные не заданы)"
	if len(d.Env) > 0 {
		maxEnv := 12
		var envList []string
		for i, e := range d.Env {
			if i >= maxEnv {
				envList = append(envList, fmt.Sprintf("...и ещё %d переменных", len(d.Env)-maxEnv))
				break
			}
			envList = append(envList, e)
		}
		envStr = strings.Join(envList, "\n  ")
	}

	ipStr := d.IPAddress
	if ipStr == "" {
		ipStr = "(не назначен)"
	}

	cmdStr := d.Command
	if cmdStr == "" {
		cmdStr = "(по умолчанию)"
	}

	return fmt.Sprintf(
		"ID: %s\n"+
			"Образ: %s\n"+
			"IP-адрес: %s\n"+
			"Команда: %s\n"+
			"Перезапусков: %d\n\n"+
			"Порты:\n  %s\n\n"+
			"Тома (Mounts):\n  %s\n\n"+
			"Переменные окружения (Env):\n  %s",
		docker.ShortID(d.ID),
		d.Image,
		ipStr,
		cmdStr,
		d.RestartCount,
		portsStr,
		mountsStr,
		envStr,
	)
}
