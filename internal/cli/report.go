package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"dockertrim/internal/analyzer"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// ConfigureColor disables ANSI color output when noColor is true or NO_COLOR is set.
func ConfigureColor(noColor bool) {
	if noColor || os.Getenv("NO_COLOR") != "" {
		lipgloss.SetColorProfile(termenv.Ascii)
	}
}

// FormatBytes formats bytes into a human-readable string (B, KB, MB, GB, TB, PB, EB).
func FormatBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	const suffixes = "KMGTPE"
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit && exp < len(suffixes)-1; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), suffixes[exp])
}

// FormatBytesSigned safely formats a signed byte count, clamping negative values to 0.
func FormatBytesSigned(b int64) string {
	if b <= 0 {
		return "0 B"
	}
	return FormatBytes(uint64(b))
}

// Truncate truncates a UTF-8 string so its terminal display width does not exceed maxWidth,
// appending an ellipsis if truncated.
func Truncate(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	var b strings.Builder
	curWidth := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if curWidth+rw > maxWidth-1 {
			break
		}
		b.WriteRune(r)
		curWidth += rw
	}
	b.WriteRune('…')
	return b.String()
}

// PadRight pads a string (UTF-8 or ANSI-styled) with trailing spaces until its terminal
// display width reaches width.
func PadRight(s string, width int) string {
	w := lipgloss.Width(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

// PrintJSON outputs the system report in JSON format to stdout.
func PrintJSON(report analyzer.SystemReport) error {
	return WriteJSON(os.Stdout, report)
}

// WriteJSON encodes any JSON-serializable payload with indentation to w.
func WriteJSON(w io.Writer, payload any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(payload)
}

// PrintSummary outputs a rich, formatted terminal overview of Docker resource health to stdout.
func PrintSummary(report analyzer.SystemReport) {
	WriteSummary(os.Stdout, report)
}

// WriteSummary renders a formatted terminal overview of Docker resource health to w.
func WriteSummary(w io.Writer, report analyzer.SystemReport) {
	headerStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#00D7D7")).
		MarginBottom(1)

	sectionStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#FFFFFF")).
		Background(lipgloss.Color("#5F00D7")).
		Padding(0, 1)

	badgeIdle := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#000000")).
		Background(lipgloss.Color("#FFAF00")).
		Padding(0, 1)

	badgeOOM := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#FFFFFF")).
		Background(lipgloss.Color("#FF0055")).
		Padding(0, 1)

	badgeLeak := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#FFFFFF")).
		Background(lipgloss.Color("#D700AF")).
		Padding(0, 1)

	badgeSafe := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#00FF87"))

	boldStyle := lipgloss.NewStyle().Bold(true)
	dimStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#767676"))
	warnStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFAF00"))
	hostWarnStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#D78700"))
	safeTagStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#00FF87"))
	cautionTagStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#FFAF00"))
	dangerTagStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#FF5555"))

	fmt.Fprintln(w, headerStyle.Render("🐳 DOCKERTRIM — Ресурсная гигиена Docker"))
	vmInfo := ""
	if report.DockerVMRAM > 0 && report.DockerVMRAM < report.HostTotalRAM {
		vmInfo = fmt.Sprintf(" | Docker VM: %s", FormatBytes(report.DockerVMRAM))
	}
	fmt.Fprintf(w, "Хост RAM: %s / %s%s | Контейнеров: %d (активных: %d)\n\n",
		FormatBytes(report.HostUsedRAM),
		FormatBytes(report.HostTotalRAM),
		vmInfo,
		report.ContainersTotal,
		report.ContainersActive,
	)

	// 1. Idle Containers & Leaks
	fmt.Fprintln(w, sectionStyle.Render(" 1. ЗАБЫТЫЕ И ПРОСТАИВАЮЩИЕ КОНТЕЙНЕРЫ (IDLE / STALE) "))
	if report.IdleContainers == 0 {
		fmt.Fprintln(w, "  ✅ Нет простаивающих контейнеров без нагрузки.")
	} else {
		fmt.Fprintf(w, "  Найдено %s контейнеров, удерживающих %s памяти:\n\n",
			badgeIdle.Render(fmt.Sprintf("%d IDLE", report.IdleContainers)),
			warnStyle.Render(FormatBytes(report.IdleRAMWasted)),
		)

		for _, c := range report.Containers {
			if c.IsIdle {
				idleHours := c.IdleDuration.Hours()
				nameCol := PadRight(boldStyle.Render(Truncate(c.Name, 24)), 24)
				fmt.Fprintf(w, "  • %s [%s]  CPU: %.1f%%  RAM: %s  (в простое: %.1f ч)\n",
					nameCol,
					dimStyle.Render(c.Project),
					c.CPUPercent,
					FormatBytes(c.MemoryUsage),
					idleHours,
				)
			}
		}
	}
	fmt.Fprintln(w)

	// 2. OOM & Leak Alerts
	if report.OOMAlertCount > 0 || report.LeakAlertCount > 0 {
		fmt.Fprintln(w, sectionStyle.Render(" 2. ПРЕДУПРЕЖДЕНИЯ О ПАМЯТИ И УТЕЧКАХ (OOM / LEAK ALERTS) "))
		for _, c := range report.Containers {
			nameCol := PadRight(Truncate(c.Name, 24), 24)
			leakSuffix := ""
			if c.IsMemoryLeak {
				leakSuffix = "  " + badgeLeak.Render(fmt.Sprintf("LEAK +%.1f MB/m", c.MemoryLeakMBPerMin))
			}

			if c.IsOOMCritical {
				fmt.Fprintf(w, "  • %s %s Использование: %.1f%% от лимита (%s / %s)%s\n",
					PadRight(badgeOOM.Render("CRITICAL OOM"), 16),
					nameCol,
					c.MemoryPercent,
					FormatBytes(c.MemoryUsage),
					FormatBytes(c.MemoryLimit),
					leakSuffix,
				)
			} else if c.IsOOMWarning {
				fmt.Fprintf(w, "  • %s %s Использование: %.1f%% от лимита (%s / %s)%s\n",
					PadRight(warnStyle.Render("[WARN 80%+]"), 16),
					nameCol,
					c.MemoryPercent,
					FormatBytes(c.MemoryUsage),
					FormatBytes(c.MemoryLimit),
					leakSuffix,
				)
			} else if c.IsHostRAMAlert {
				poolLabel := "RAM хоста"
				if report.DockerVMRAM > 0 && report.DockerVMRAM < report.HostTotalRAM {
					poolLabel = "Docker VM RAM"
				}
				fmt.Fprintf(w, "  • %s %s Без лимита, занимает %.1f%% %s (%s)%s\n",
					PadRight(hostWarnStyle.Render("[RAM >30%]"), 16),
					nameCol,
					c.MemoryPercent,
					poolLabel,
					FormatBytes(c.MemoryUsage),
					leakSuffix,
				)
			} else if c.IsMemoryLeak {
				fmt.Fprintf(w, "  • %s %s Устойчивый рост RAM (+%.1f MB/мин, сейчас %s)\n",
					PadRight(badgeLeak.Render("RAM LEAK"), 16),
					nameCol,
					c.MemoryLeakMBPerMin,
					FormatBytes(c.MemoryUsage),
				)
			}
		}
		fmt.Fprintln(w)
	}

	// 3. Disk Reclaimable Audit
	fmt.Fprintln(w, sectionStyle.Render(" 3. АУДИТ ДИСКОВОГО ПРОСТРАНСТВА (RECLAIMABLE DISK) "))
	fmt.Fprintf(w, "  Общий объем Docker на диске: %s\n", FormatBytesSigned(report.Disk.TotalDockerSpace))
	fmt.Fprintf(w, "  Доступно для БЕЗОПАСНОГО освобождения: %s\n\n",
		badgeSafe.Render(FormatBytesSigned(report.Disk.SafeReclaimable)),
	)

	if len(report.Disk.Items) == 0 {
		fmt.Fprintln(w, "  ✅ Нет объектов, требующих очистки.")
	} else {
		for _, item := range report.Disk.Items {
			var riskTag string
			switch item.Risk {
			case analyzer.RiskSafe:
				riskTag = PadRight(safeTagStyle.Render("[БЕЗОПАСНО]"), 16)
			case analyzer.RiskCaution:
				riskTag = PadRight(cautionTagStyle.Render("[ОСТОРОЖНО]"), 16)
			case analyzer.RiskDangerous:
				riskTag = PadRight(dangerTagStyle.Render("[ОПАСНО: ТОМА]"), 16)
			default:
				riskTag = PadRight(cautionTagStyle.Render("[ОСТОРОЖНО]"), 16)
			}

			nameCol := PadRight(Truncate(item.Name, 38), 38)
			fmt.Fprintf(w, "  %s %s %10s  %s\n",
				riskTag,
				nameCol,
				FormatBytesSigned(item.Size),
				dimStyle.Render(item.Description),
			)
		}
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, dimStyle.Render(strings.Repeat("─", 75)))
	fmt.Fprintln(w, "Запустите "+boldStyle.Render("dockertrim")+" без флагов для интерактивного TUI управления.")
}
