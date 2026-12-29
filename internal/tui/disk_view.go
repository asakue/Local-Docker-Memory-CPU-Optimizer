package tui

import (
	"fmt"
	"strings"

	"dockertrim/internal/analyzer"
	"dockertrim/internal/cli"

	"github.com/charmbracelet/lipgloss"
)

// RenderDiskView renders the Disk & Reclaimable Space tab.
func RenderDiskView(
	disk analyzer.DiskAuditSummary,
	cursorIndex int,
	width int,
) string {
	if len(disk.Items) == 0 {
		return lipgloss.NewStyle().Padding(2, 4).Render("Аудит диска завершен: объекты для очистки не обнаружены.\nНажмите 'R' для повторного сканирования.")
	}

	panelWidth := max(60, width-4)

	// 1. Top Summary Banner
	var selectedBytes int64
	for _, it := range disk.Items {
		if it.Selected && it.Size > 0 {
			selectedBytes += it.Size
		}
	}

	totalDockerStr := cli.FormatBytesSigned(disk.TotalDockerSpace)
	safeReclaimStr := cli.FormatBytesSigned(disk.SafeReclaimable)
	selectedStr := cli.FormatBytesSigned(selectedBytes)

	headerBox := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(ColorPrimary).
		Padding(1, 2).
		Width(panelWidth).
		Render(fmt.Sprintf(
			"💾 ВСЕГО ЗАНИМАЕТ DOCKER: %s\n"+
				"🟢 ДОСТУПНО ДЛЯ БЕЗОПАСНОГО ОСВОБОЖДЕНИЯ: %s\n"+
				"✨ ВЫБРАНО К ОЧИСТКЕ СЕЙЧАС: %s",
			lipgloss.NewStyle().Bold(true).Render(totalDockerStr),
			lipgloss.NewStyle().Bold(true).Foreground(ColorSafe).Render(safeReclaimStr),
			lipgloss.NewStyle().Bold(true).Foreground(ColorPrimary).Render(selectedStr),
		))

	// 2. Interactive Category List
	var rows []string
	rows = append(rows, lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#FFFFFF")).
		Background(lipgloss.Color("#252535")).
		Padding(0, 1).
		Width(panelWidth).
		Render(" КАТЕГОРИИ ДЛЯ ОЧИСТКИ (Пробел — отметить / снять, Enter — очистить выбранное)"),
	)

	safeStyle := lipgloss.NewStyle().Foreground(ColorSafe)
	cautionStyle := lipgloss.NewStyle().Foreground(ColorWarning)
	dangerStyle := lipgloss.NewStyle().Foreground(ColorDanger)
	mutedStyle := lipgloss.NewStyle().Foreground(ColorMuted)

	for i, item := range disk.Items {
		chk := "[ ]"
		if item.Selected {
			chk = "[✓]"
		}

		var riskBadge string
		switch item.Risk {
		case analyzer.RiskSafe:
			riskBadge = cli.PadRight(safeStyle.Render("[Безопасно]"), 15)
		case analyzer.RiskCaution:
			riskBadge = cli.PadRight(cautionStyle.Render("[Осторожно]"), 15)
		case analyzer.RiskDangerous:
			riskBadge = cli.PadRight(dangerStyle.Render("[ОПАСНО: ТОМА]"), 15)
		default:
			riskBadge = cli.PadRight(cautionStyle.Render("[Осторожно]"), 15)
		}

		sizeStr := fmt.Sprintf("%10s", cli.FormatBytesSigned(item.Size))

		rowContent := strings.Join([]string{
			cli.PadRight(chk, 4),
			riskBadge,
			cli.PadRight(cli.Truncate(item.Name, 35), 35),
			sizeStr,
			"  " + mutedStyle.Render(item.Description),
		}, " ")

		if i == cursorIndex {
			rows = append(rows, RowCursorStyle.Width(panelWidth).Render("> "+rowContent))
		} else if item.Selected {
			rows = append(rows, RowSelectedStyle.Width(panelWidth).Render("  "+rowContent))
		} else {
			rows = append(rows, "  "+rowContent)
		}
	}

	// 3. Safety Notice Banner
	safetyNote := lipgloss.NewStyle().
		Foreground(ColorMuted).
		MarginTop(1).
		Render("🛡️  Защита данных: Непривязанные тома (Unused Volumes) исключены из автоочистки\n   и требуют двойного подтверждения, чтобы защитить локальные базы данных (PostgreSQL, MySQL и др.).")

	itemsList := strings.Join(rows, "\n")
	return lipgloss.JoinVertical(lipgloss.Left, headerBox, "", itemsList, safetyNote)
}
