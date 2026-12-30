package tui

import (
	"fmt"
	"strings"
	"time"

	"dockertrim/internal/analyzer"
	"dockertrim/internal/docker"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const (
	diskRefreshInterval = 30 * time.Second
	maxActionWorkers    = 4
)

// FilterMode controls which containers are shown in the Containers tab.
type FilterMode int

const (
	FilterAll FilterMode = iota
	FilterRunning
	FilterIdle
	FilterAlerts
)

// Label returns a Russian human-readable label for the filter mode.
func (f FilterMode) Label() string {
	switch f {
	case FilterRunning:
		return "Активные"
	case FilterIdle:
		return "Только Idle"
	case FilterAlerts:
		return "OOM / Leak"
	default:
		return "Все"
	}
}

// Messages
type tickMsg time.Time

type dataLoadedMsg struct {
	seq          uint64
	containers   []analyzer.ContainerMetrics
	disk         analyzer.DiskAuditSummary
	diskIncluded bool
	hostTotal    uint64
	hostUsed     uint64
	dockerVMRAM  uint64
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
	memTracker         *analyzer.MemoryTracker
	keys               KeyMap
	currentTab         ActiveTab
	containers         []analyzer.ContainerMetrics
	diskSummary        analyzer.DiskAuditSummary
	selectedContainers map[string]bool
	containersCursor   int
	diskCursor         int
	sortBy             string // "mem", "cpu", "name"
	filterMode         FilterMode
	searchQuery        string
	searchActive       bool
	hostTotalRAM       uint64
	hostUsedRAM        uint64
	dockerVMRAM        uint64
	modal              ModalState
	toastMessage       string
	toastIsError       bool
	idleCfg            analyzer.IdleConfig
	oomCfg             analyzer.OOMConfig
	configPath         string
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
	return NewModelWithConfig(dockerSvc, idleCfg, oomCfg, "", isDemo)
}

// NewModelWithConfig creates a new TUI model aware of the active .dockertrim.json path.
func NewModelWithConfig(dockerSvc *docker.DockerService, idleCfg analyzer.IdleConfig, oomCfg analyzer.OOMConfig, configPath string, isDemo bool) Model {
	sp := spinner.New()
	sp.Spinner = spinner.MiniDot
	sp.Style = lipgloss.NewStyle().Foreground(ColorPrimary).Bold(true)

	return Model{
		dockerSvc:          dockerSvc,
		memTracker:         analyzer.NewMemoryTracker(),
		keys:               DefaultKeyMap(),
		currentTab:         TabContainers,
		selectedContainers: make(map[string]bool),
		sortBy:             "mem",
		idleCfg:            idleCfg,
		oomCfg:             oomCfg,
		configPath:         configPath,
		width:              100,
		height:             30,
		isDemo:             isDemo,
		spinner:            sp,
		isLoadingData:      true,
		loadSeq:            1,
	}
}

// Init starts the periodic ticker and loads initial data (including disk audit).
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.loadDataCmd(true), tickCmd())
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
				m.stepDemoTick()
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
		if msg.seq != 0 && msg.seq < m.loadSeq {
			return m, nil
		}
		m.isLoadingData = false
		if msg.err != nil {
			m.toastMessage = "Ошибка подключения к Docker: " + msg.err.Error()
			m.toastIsError = true
			if len(msg.containers) > 0 {
				m.applyLoadedContainers(msg.containers, msg.hostTotal, msg.hostUsed, msg.dockerVMRAM)
			}
			return m, nil
		}

		if m.isDemo {
			m.demoInitialized = true
		}

		m.applyLoadedContainers(msg.containers, msg.hostTotal, msg.hostUsed, msg.dockerVMRAM)

		if msg.diskIncluded {
			m.lastDiskAudit = time.Now()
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
		if m.isProcessing {
			if key.Matches(msg, m.keys.Quit) {
				m.quitting = true
				return m, tea.Quit
			}
			return m, nil
		}

		if m.modal.Active {
			return m.handleModalKeys(msg)
		}

		// When search input is active, route typing to search bar
		if m.currentTab == TabContainers && m.searchActive {
			return m.handleSearchKeys(msg)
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

		if m.currentTab == TabContainers {
			return m.handleContainersKeys(msg)
		}
		return m.handleDiskKeys(msg)
	}

	return m, nil
}

func (m Model) handleModalKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.modal.IsViewer {
		lines := strings.Split(m.modal.ViewText, "\n")
		maxVisible := max(6, m.height-10)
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

func (m Model) maybeRefreshDiskOnTabSwitch() (tea.Model, tea.Cmd) {
	if !m.isDemo && !m.isLoadingData && (m.lastDiskAudit.IsZero() || time.Since(m.lastDiskAudit) >= diskRefreshInterval) {
		m.isLoadingData = true
		m.loadSeq++
		return m, m.loadDataCmd(true)
	}
	return m, nil
}

// View renders the complete UI screen, centering active modals/overlays cleanly in viewport.
func (m Model) View() string {
	if m.quitting {
		return "До свидания! Ресурсная гигиена Docker сохранена. 🐳\n"
	}

	// Render processing or active modal as centered full-screen overlay so it never scrolls off-screen
	if m.isProcessing {
		return RenderProcessingModal(m.spinner.View(), m.processingTitle, m.processingMsg, m.width, m.height)
	}
	if m.modal.Active {
		return RenderModal(m.modal, m.width, m.height)
	}

	// 1. Navigation Tabs
	tabs := RenderTabs(m.currentTab, len(m.containers), m.diskSummary.SafeReclaimable)

	// 2. Active Tab Content
	var content string
	if m.currentTab == TabContainers {
		visible := m.filteredContainers()
		content = RenderContainersView(
			visible,
			m.selectedContainers,
			m.containersCursor,
			m.hostTotalRAM,
			m.hostUsedRAM,
			m.sortBy,
			m.width,
			m.height,
			ContainersViewOptions{
				DockerVMRAM:  m.dockerVMRAM,
				TotalCount:   len(m.containers),
				FilterMode:   m.filterMode,
				SearchQuery:  m.searchQuery,
				SearchActive: m.searchActive,
			},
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

	// 4. Contextual Footer
	var footerText string
	if m.currentTab == TabContainers {
		selCount := len(m.selectedContainers)
		selInfo := ""
		if selCount > 0 {
			selInfo = fmt.Sprintf(" | Выбрано: %d", selCount)
		}
		footerText = fmt.Sprintf(
			"%s %s │ %s %s %s%s │ %s %s %s %s %s %s │ %s %s %s │ %s %s %s │ %s %s",
			KeyStyle.Render("↑/↓"), KeyStyle.Render("Tab"),
			KeyStyle.Render("Space"), KeyStyle.Render("a(все)"), KeyStyle.Render("I(idle)"), selInfo,
			KeyStyle.Render("S(start)"), KeyStyle.Render("s(stop)"), KeyStyle.Render("P(проект)"), KeyStyle.Render("p(pause)"), KeyStyle.Render("r(rest)"), KeyStyle.Render("x(rm)"),
			KeyStyle.Render("/(поиск)"), KeyStyle.Render("f(фильтр)"), KeyStyle.Render("g(игнор)"),
			KeyStyle.Render("l(логи)"), KeyStyle.Render("i(инфо)"), KeyStyle.Render("m/u/n(сорт)"),
			KeyStyle.Render("R"), KeyStyle.Render("q"),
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
