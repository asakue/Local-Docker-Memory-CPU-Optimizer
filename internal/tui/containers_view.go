package tui

import (
	"fmt"
	"strings"

	"dockertrim/internal/analyzer"
	"dockertrim/internal/cli"

	"github.com/charmbracelet/lipgloss"
)

// RenderContainersView renders the Containers tab with proper column alignment and viewport scrolling.
func RenderContainersView(
	containers []analyzer.ContainerMetrics,
	selectedMap map[string]bool,
	cursorIndex int,
	hostTotalRAM uint64,
	hostUsedRAM uint64,
	sortBy string,
	width int,
	height int,
) string {
	if len(containers) == 0 {
		return lipgloss.NewStyle().Padding(2, 4).Render("Контейнеры не найдены или Docker Daemon не отвечает.\nНажмите 'R' для повторной попытки.")
	}

	panelWidth := max(60, width-2)

	// 1. Stats Bar
	activeCount := 0
	idleCount := 0
	var idleRAMWasted uint64
	oomCount := 0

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
	}

	statsText := fmt.Sprintf("Активных: %d/%d  │  Хост RAM: %s / %s  │  Сортировка: %s",
		activeCount, len(containers),
		cli.FormatBytes(hostUsedRAM), cli.FormatBytes(hostTotalRAM),
		sortBy,
	)

	var idleBadge string
	if idleCount > 0 {
		idleBadge = "  " + BadgeIdle.Render(fmt.Sprintf("%d IDLE (удерживают %s RAM)", idleCount, cli.FormatBytes(idleRAMWasted)))
	}

	var oomBadge string
	if oomCount > 0 {
		oomBadge = "  " + BadgeOOM.Render(fmt.Sprintf("%d OOM ALERTS", oomCount))
	}

	topBar := HeaderStyle.Width(panelWidth).Render(statsText + idleBadge + oomBadge)

	// 2. Table Header
	tblHeader := fmt.Sprintf("   %-4s %-22s %-11s %-7s %-24s %-18s %s",
		"SEL", "КОНТЕЙНЕР", "СТАТУС", "CPU%", "RAM (ИСПОЛЬЗОВАНО/ЛИМИТ)", "NET I/O", "ИНДИКАТОРЫ",
	)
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

		// Checkbox
		chk := "[ ]"
		if selectedMap[c.ID] {
			chk = "[✓]"
		}

		// Status styled AFTER padding so ANSI sequences never break column width
		statusRaw := padRight(truncate("○ "+c.Status, 11), 11)
		var statusStr string
		switch c.Status {
		case "running":
			statusStr = statusRunningStyle.Render(padRight("● running", 11))
		case "paused":
			statusStr = statusPausedStyle.Render(padRight("⏸ paused", 11))
		default:
			statusStr = statusOtherStyle.Render(statusRaw)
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

		// Flags & Badges
		var flags []string
		if c.IsIdle {
			flags = append(flags, BadgeIdle.Render("IDLE"))
		}
		if c.IsOOMCritical {
			flags = append(flags, BadgeOOM.Render("OOM-CRIT!"))
		} else if c.IsOOMWarning {
			flags = append(flags, warnStyle.Render("[WARN >80%]"))
		} else if c.IsHostRAMAlert {
			flags = append(flags, hostWarnStyle.Render("[RAM >30%]"))
		}
		flagsStr := strings.Join(flags, " ")

		cpuStr := fmt.Sprintf("%5.1f%%", c.CPUPercent)
		rowText := fmt.Sprintf(" %-4s %-22s %s %-7s %-24s %-18s %s",
			chk,
			padRight(truncate(c.Name, 21), 22),
			statusStr,
			cpuStr,
			padRight(truncate(ramStr, 23), 24),
			padRight(truncate(netStr, 17), 18),
			flagsStr,
		)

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
	maxRows := max(6, height-11)
	startLine := 0
	if len(allLines) > maxRows {
		// Center cursor comfortably in viewport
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
	return lipgloss.JoinVertical(lipgloss.Left, topBar, tblHeaderStyled, tableBody)
}

// truncate safely truncates a UTF-8 string by rune count, adding an ellipsis if truncated.
func truncate(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) > maxRunes {
		if maxRunes == 1 {
			return "…"
		}
		return string(runes[:maxRunes-1]) + "…"
	}
	return s
}

// padRight pads a UTF-8 string with trailing spaces to reach the target rune width.
func padRight(s string, width int) string {
	n := len([]rune(s))
	if n >= width {
		return s
	}
	return s + strings.Repeat(" ", width-n)
}
