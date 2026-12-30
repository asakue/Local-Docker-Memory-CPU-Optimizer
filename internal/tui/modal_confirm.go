package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// ModalState represents the state of a confirmation dialog or scrollable viewer.
type ModalState struct {
	Active      bool
	Title       string
	Message     string
	ActionType  string   // "start", "stop", "pause", "restart", "remove", "prune", "logs", "inspect"
	TargetIDs   []string // container IDs or category IDs
	TargetNames []string // container names or category names
	IsDangerous bool
	ConfirmStep int // 1 = initial confirm, 2 = final confirmation for dangerous volume prune
	IsViewer    bool
	ViewText    string
	ViewScroll  int
}

// RenderModal renders a full-screen centered overlay dialog clamped to terminal dimensions.
func RenderModal(modal ModalState, screenWidth, screenHeight int) string {
	if !modal.Active {
		return ""
	}

	if screenWidth < 44 {
		screenWidth = 44
	}
	if screenHeight < 16 {
		screenHeight = 16
	}

	if modal.IsViewer {
		boxWidth := min(88, max(40, screenWidth-6))
		title := lipgloss.NewStyle().
			Bold(true).
			Foreground(ColorPrimary).
			Render("📋  " + modal.Title)

		lines := strings.Split(modal.ViewText, "\n")
		maxVisible := max(6, screenHeight-10)
		scroll := modal.ViewScroll
		maxScroll := max(0, len(lines)-maxVisible)
		if scroll > maxScroll {
			scroll = maxScroll
		}
		if scroll < 0 {
			scroll = 0
		}

		end := min(len(lines), scroll+maxVisible)
		visibleText := strings.Join(lines[scroll:end], "\n")

		var scrollInfo string
		if len(lines) > maxVisible {
			scrollInfo = lipgloss.NewStyle().
				Foreground(ColorMuted).
				Render(fmt.Sprintf("Строки %d–%d из %d  │  ↑/↓ / Space / PgUp / PgDn прокрутка", scroll+1, end, len(lines)))
		}

		closeBtn := lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(ColorSecondary).
			Padding(0, 2).
			Render("[ Esc / Enter / q ] Закрыть")

		parts := []string{
			title,
			"",
			lipgloss.NewStyle().Foreground(lipgloss.Color("#E0E0E0")).Width(boxWidth - 6).Render(visibleText),
			"",
		}
		if scrollInfo != "" {
			parts = append(parts, scrollInfo)
		}
		parts = append(parts, closeBtn)

		dialog := ModalBoxStyle.Width(boxWidth).Render(lipgloss.JoinVertical(lipgloss.Left, parts...))
		return lipgloss.Place(screenWidth, screenHeight, lipgloss.Center, lipgloss.Center, dialog)
	}

	boxWidth := min(68, max(40, screenWidth-6))
	titleColor := ColorPrimary
	if modal.IsDangerous {
		titleColor = ColorDanger
	}

	titlePrefix := "⚠️  "
	titleText := modal.Title
	msgText := modal.Message
	yesLabel := "[ Y / Enter ] Подтвердить"

	if modal.IsDangerous && modal.ActionType == "prune" && modal.ConfirmStep == 2 {
		titlePrefix = "🚨  "
		titleText = "ПОДТВЕРДИТЕ ПОВТОРНО (ШАГ 2/2): УДАЛЕНИЕ ТОМОВ!"
		msgText = "Выбранные тома (Volumes) и данные в них будут удалены БЕЗВОЗВРАТНО.\nВы абсолютно уверены, что хотите продолжить?"
		yesLabel = "[ Y / Enter ] ДА, УДАЛИТЬ НАВСЕГДА"
	} else if modal.IsDangerous && modal.ActionType == "prune" {
		yesLabel = "[ Y / Enter ] Далее (шаг 1/2)"
	}

	title := lipgloss.NewStyle().
		Bold(true).
		Foreground(titleColor).
		Render(titlePrefix + titleText)

	var targetsList string
	if len(modal.TargetNames) > 0 {
		maxShow := 8
		var shown []string
		for i, name := range modal.TargetNames {
			if i >= maxShow {
				shown = append(shown, fmt.Sprintf("...и ещё %d элементов", len(modal.TargetNames)-maxShow))
				break
			}
			shown = append(shown, "  • "+name)
		}
		targetsList = "\n" + strings.Join(shown, "\n") + "\n"
	}

	btnYes := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#FFFFFF")).
		Background(titleColor).
		Padding(0, 2).
		Render(yesLabel)

	btnNo := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#FFFFFF")).
		Background(ColorMuted).
		Padding(0, 2).
		Render("[ Esc / N ] Отмена")

	buttons := lipgloss.JoinHorizontal(lipgloss.Center, btnYes, "   ", btnNo)

	content := lipgloss.JoinVertical(
		lipgloss.Left,
		title,
		"",
		lipgloss.NewStyle().Width(boxWidth-6).Render(msgText),
		targetsList,
		"",
		buttons,
	)

	dialog := ModalBoxStyle.
		BorderForeground(titleColor).
		Width(boxWidth).
		Render(content)
	return lipgloss.Place(screenWidth, screenHeight, lipgloss.Center, lipgloss.Center, dialog)
}

// RenderProcessingModal renders a centered overlay progress dialog during async operations.
func RenderProcessingModal(spView, titleText, message string, screenWidth, screenHeight int) string {
	if screenWidth < 44 {
		screenWidth = 44
	}
	if screenHeight < 12 {
		screenHeight = 12
	}
	boxWidth := min(72, max(40, screenWidth-6))

	if titleText == "" {
		titleText = "⏳  ВЫПОЛНЕНИЕ ОПЕРАЦИИ DOCKER..."
	}

	title := lipgloss.NewStyle().
		Bold(true).
		Foreground(ColorPrimary).
		Render(titleText)

	spinnerLine := fmt.Sprintf("  %s  %s",
		spView,
		lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#00FF87")).Render(message),
	)

	subtext := lipgloss.NewStyle().
		Foreground(ColorMuted).
		Width(boxWidth - 6).
		Render("  Пожалуйста, подождите: операция выполняется через Docker Daemon...")

	box := ModalBoxStyle.
		BorderForeground(ColorSafe).
		Width(boxWidth).
		Render(lipgloss.JoinVertical(
			lipgloss.Left,
			title,
			"",
			spinnerLine,
			"",
			subtext,
		))

	return lipgloss.Place(screenWidth, screenHeight, lipgloss.Center, lipgloss.Center, box)
}
