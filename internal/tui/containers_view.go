package tui

import (
	"fmt"
	"strings"

	"dockertrim/internal/analyzer"
	"dockertrim/internal/cli"

	"github.com/charmbracelet/lipgloss"
)

// ContainersViewOptions carries filter/search/VM context for rendering the containers tab.
type ContainersViewOptions struct {
	DockerVMRAM  uint64
	TotalCount   int
	FilterMode   FilterMode
	SearchQuery  string
	SearchActive bool
}

// RenderContainersView renders the Containers tab with display-width-accurate column alignment,
// sparklines, leak badges, Docker VM RAM info, search/filter bar, and viewport scrolling.
func RenderContainersView(
	containers []analyzer.ContainerMetrics,
	selectedMap map[string]bool,
	cursorIndex int,
	hostTotalRAM uint64,
	hostUsedRAM uint64,
	sortBy string,
	width int,
	height int,
	opts ...ContainersViewOptions,
) string {
	var opt ContainersViewOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if opt.TotalCount == 0 {
		opt.TotalCount = len(containers)
	}

	panelWidth := max(60, width-2)

	// 1. Stats Bar
	activeCount := 0
	idleCount := 0
	var idleRAMWasted uint64
	oomCount := 0
	leakCount := 0

	for _, c := range containers {
		if c.Status == "running" {
			activeCount++
		}
		if c.IsIdle {
			idleCount++
			idleRAMWasted += c.MemoryUsage
		}
		if c.IsOOMCritical || c.IsOOMWarning || c.IsHostRAMAlert {
			oomCount++
		}
		if c.IsMemoryLeak {
			leakCount++
		}
	}

	vmText := ""
	if opt.DockerVMRAM > 0 && opt.DockerVMRAM < hostTotalRAM {
		vmText = fmt.Sprintf("  │  Docker VM: %s", cli.FormatBytes(opt.DockerVMRAM))
	}

	statsText := fmt.Sprintf("Активных: %d/%d  │  Хост RAM: %s / %s%s  │  Сорт: %s",
		activeCount, len(containers),
		cli.FormatBytes(hostUsedRAM), cli.FormatBytes(hostTotalRAM),
		vmText,
		sortBy,
	)

	var badges []string
	if idleCount > 0 {
		badges = append(badges, BadgeIdle.Render(fmt.Sprintf("%d IDLE (%s)", idleCount, cli.FormatBytes(idleRAMWasted))))
	}
	if oomCount > 0 {
		badges = append(badges, BadgeOOM.Render(fmt.Sprintf("%d OOM", oomCount)))
	}
	if leakCount > 0 {
		badges = append(badges, BadgeLeak.Render(fmt.Sprintf("%d LEAK", leakCount)))
	}

	barContent := statsText
	if len(badges) > 0 {
		barContent += "  " + strings.Join(badges, " ")
	}
	topBar := HeaderStyle.Width(panelWidth).Render(barContent)

	// 1b. Optional Filter / Search Bar
	var filterBar string
	if opt.SearchActive || opt.SearchQuery != "" || opt.FilterMode != FilterAll {
		searchLabel := opt.SearchQuery
		if opt.SearchActive {
			searchLabel += "▌"
		}
		if searchLabel == "" {
			searchLabel = "(введите имя/проект/образ, Enter — применить, Esc — сбросить)"
		}
		filterInfo := fmt.Sprintf("🔍 Поиск: %s  │  Фильтр [f]: %s  │  Показано: %d из %d",
			searchLabel, opt.FilterMode.Label(), len(containers), opt.TotalCount)
		filterBar = lipgloss.NewStyle().
			Foreground(ColorPrimary).
			Background(lipgloss.Color("#1E2030")).
			Padding(0, 1).
			Width(panelWidth).
			Render(filterInfo)
	}

	if len(containers) == 0 {
		emptyMsg := "Контейнеры не найдены или Docker Daemon не отвечает.\nНажмите 'R' для повторной попытки."
		if opt.TotalCount > 0 {
			emptyMsg = fmt.Sprintf("По текущему фильтру (%s / %q) контейнеры не найдены.\nНажмите 'f' для смены фильтра или Esc для сброса поиска.", opt.FilterMode.Label(), opt.SearchQuery)
		}
		body := lipgloss.NewStyle().Padding(2, 4).Render(emptyMsg)
		if filterBar != "" {
			return lipgloss.JoinVertical(lipgloss.Left, topBar, filterBar, body)
		}
		return lipgloss.JoinVertical(lipgloss.Left, topBar, body)
	}

	// 2. Table Header (display-width padded so Cyrillic headers align with data rows)
	tblHeader := "   " + strings.Join([]string{
		cli.PadRight("SEL", 4),
		cli.PadRight("КОНТЕЙНЕР", 22),
		cli.PadRight("СТАТУС", 12),
		cli.PadRight("CPU%", 7),
		cli.PadRight("RAM (ИСПОЛЬЗОВАНО/ЛИМИТ)", 25),
		cli.PadRight("NET I/O", 18),
		"ИНДИКАТОРЫ",
	}, " ")
	tblHeaderStyled := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#A0A0B0")).
		Background(lipgloss.Color("#252535")).
		Width(panelWidth).
		Render(tblHeader)

	// 3. Build all display lines grouped by Docker-Compose project and track cursor line
	type displayLine struct {
		text string
	}
	var allLines []displayLine
	cursorLineIdx := 0
	currentProject := ""

	statusRunningStyle := lipgloss.NewStyle().Foreground(ColorSafe)
	statusPausedStyle := lipgloss.NewStyle().Foreground(ColorWarning)
	statusOtherStyle := lipgloss.NewStyle().Foreground(ColorMuted)
	warnStyle := lipgloss.NewStyle().Bold(true).Foreground(ColorWarning)
	hostWarnStyle := lipgloss.NewStyle().Foreground(ColorWarning)
	sparkStyle := lipgloss.NewStyle().Foreground(ColorPrimary)
	projHeaderStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#00E5FF")).
		Background(lipgloss.Color("#1E1E2E"))

	for i, c := range containers {
		if c.Project != currentProject {
			if currentProject != "" {
				allLines = append(allLines, displayLine{text: ""})
			}
			currentProject = c.Project
			projectTitle := fmt.Sprintf(" 📦 Проект: %s ", strings.ToUpper(currentProject))
			allLines = append(allLines, displayLine{text: projHeaderStyle.Render(projectTitle)})
		}

		// Checkbox (display-width padded so [✓] and [ ] take identical terminal columns)
		chk := "[ ]"
		if selectedMap[c.ID] {
			chk = "[✓]"
		}

		// Status styled and display-width padded
		var statusStr string
		switch c.Status {
		case "running":
			statusStr = cli.PadRight(statusRunningStyle.Render("● running"), 12)
		case "paused":
			statusStr = cli.PadRight(statusPausedStyle.Render("⏸ paused"), 12)
		default:
			statusStr = cli.PadRight(statusOtherStyle.Render(cli.Truncate("○ "+c.Status, 12)), 12)
		}

		// RAM display
		var ramStr string
		if c.HasCustomLimit && c.MemoryLimit > 0 {
			ramStr = fmt.Sprintf("%s / %s (%.0f%%)", cli.FormatBytes(c.MemoryUsage), cli.FormatBytes(c.MemoryLimit), c.MemoryPercent)
		} else {
			ramStr = fmt.Sprintf("%s (No limit)", cli.FormatBytes(c.MemoryUsage))
		}

		// Net I/O
		netStr := fmt.Sprintf("↓%s ↑%s", cli.FormatBytes(c.NetRxBytes), cli.FormatBytes(c.NetTxBytes))

		// Flags, Sparkline & Badges
		var flags []string
		if sp := analyzer.Sparkline(c.MemoryHistory, 7); sp != "" {
			flags = append(flags, sparkStyle.Render(sp))
		}
		if c.IsMemoryLeak {
			flags = append(flags, BadgeLeak.Render(fmt.Sprintf("LEAK +%.1fM/m", c.MemoryLeakMBPerMin)))
		}
		if c.IsIdle {
			flags = append(flags, BadgeIdle.Render("IDLE"))
		}
		if c.IsOOMCritical {
			flags = append(flags, BadgeOOM.Render("OOM-CRIT!"))
		} else if c.IsOOMWarning {
			flags = append(flags, warnStyle.Render("[WARN >80%]"))
		} else if c.IsHostRAMAlert {
			label := "[RAM >30%]"
			if opt.DockerVMRAM > 0 && opt.DockerVMRAM < hostTotalRAM {
				label = "[VM >30%]"
			}
			flags = append(flags, hostWarnStyle.Render(label))
		}
		flagsStr := strings.Join(flags, " ")

		cpuStr := fmt.Sprintf("%5.1f%%", c.CPUPercent)
		rowText := " " + strings.Join([]string{
			cli.PadRight(chk, 4),
			cli.PadRight(cli.Truncate(c.Name, 22), 22),
			statusStr,
			cli.PadRight(cpuStr, 7),
			cli.PadRight(cli.Truncate(ramStr, 25), 25),
			cli.PadRight(cli.Truncate(netStr, 18), 18),
			flagsStr,
		}, " ")

		if i == cursorIndex {
			cursorLineIdx = len(allLines)
			allLines = append(allLines, displayLine{text: RowCursorStyle.Width(panelWidth).Render("> " + rowText)})
		} else if selectedMap[c.ID] {
			allLines = append(allLines, displayLine{text: RowSelectedStyle.Width(panelWidth).Render("  " + rowText)})
		} else {
			allLines = append(allLines, displayLine{text: "  " + rowText})
		}
	}

	// 4. Viewport windowing so large container lists never overflow the terminal
	reservedLines := 11
	if filterBar != "" {
		reservedLines++
	}
	maxRows := max(6, height-reservedLines)
	startLine := 0
	if len(allLines) > maxRows {
		startLine = cursorLineIdx - maxRows/2
		if startLine < 0 {
			startLine = 0
		}
		if startLine+maxRows > len(allLines) {
			startLine = len(allLines) - maxRows
		}
	}
	endLine := min(len(allLines), startLine+maxRows)

	visible := make([]string, 0, endLine-startLine+2)
	if startLine > 0 {
		visible = append(visible, lipgloss.NewStyle().Foreground(ColorMuted).Render(fmt.Sprintf("  ▲ выше скрыто строк: %d", startLine)))
	}
	for _, l := range allLines[startLine:endLine] {
		visible = append(visible, l.text)
	}
	if endLine < len(allLines) {
		visible = append(visible, lipgloss.NewStyle().Foreground(ColorMuted).Render(fmt.Sprintf("  ▼ ниже скрыто строк: %d", len(allLines)-endLine)))
	}

	tableBody := strings.Join(visible, "\n")
	if filterBar != "" {
		return lipgloss.JoinVertical(lipgloss.Left, topBar, filterBar, tblHeaderStyled, tableBody)
	}
	return lipgloss.JoinVertical(lipgloss.Left, topBar, tblHeaderStyled, tableBody)
}

// truncate is kept as a package-level helper delegating to cli.Truncate.
func truncate(s string, maxWidth int) string {
	return cli.Truncate(s, maxWidth)
}

// padRight is kept as a package-level helper delegating to cli.PadRight.
func padRight(s string, width int) string {
	return cli.PadRight(s, width)
}
