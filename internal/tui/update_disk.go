package tui

import (
	"fmt"

	"dockertrim/internal/analyzer"
	"dockertrim/internal/cli"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
)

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
