package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"dockertrim/internal/analyzer"
	"dockertrim/internal/cli"
	"dockertrim/internal/docker"
	"dockertrim/internal/logger"
	"dockertrim/internal/tui"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/shirou/gopsutil/v3/mem"
)

// version is set at build time via -ldflags "-X main.version=vX.Y.Z".
var version = "dev"

func pauseIfWindowsInteractive() {
	if runtime.GOOS != "windows" {
		return
	}
	if fi, err := os.Stdin.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) != 0 {
		fmt.Println("\nНажмите Enter для выхода...")
		_, _ = bufio.NewReader(os.Stdin).ReadBytes('\n')
	}
}

func dockerHintForOS() string {
	if runtime.GOOS == "windows" {
		return "Убедитесь, что Docker Desktop запущен (npipe:////./pipe/dockerDesktopLinuxEngine)."
	}
	return "Убедитесь, что Docker Daemon запущен и доступен сокет (/var/run/docker.sock или DOCKER_HOST)."
}

func main() {
	os.Exit(runArgs(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func runArgs(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dockertrim", flag.ContinueOnError)
	fs.SetOutput(stderr)

	summaryFlag := fs.Bool("summary", false, "Вывести краткий текстовый отчет анализа без запуска TUI")
	fs.BoolVar(summaryFlag, "s", false, "Вывести краткий текстовый отчет (сокращение для --summary)")

	jsonFlag := fs.Bool("json", false, "Вывести отчет анализа в формате JSON")
	fs.BoolVar(jsonFlag, "j", false, "Вывести отчет в JSON (сокращение для --json)")

	demoFlag := fs.Bool("demo", false, "Демонстрационный режим с тестовыми данными (без реального Docker)")
	fs.BoolVar(demoFlag, "d", false, "Демо-режим (сокращение для --demo)")

	pruneSafeFlag := fs.Bool("prune-safe", false, "Неинтерактивно очистить только безопасные категории (Build Cache, Dangling Images, Stopped Containers)")
	dryRunFlag := fs.Bool("dry-run", false, "Показать план очистки для --prune-safe без удаления данных")
	noColorFlag := fs.Bool("no-color", false, "Отключить ANSI-цвета (также поддерживается переменная NO_COLOR)")
	logFileFlag := fs.String("log-file", "", "Путь к файлу журнала (по умолчанию системная кэш-директория)")
	configFlag := fs.String("config", "", "Путь к файлу конфигурации .dockertrim.json")

	versionFlag := fs.Bool("version", false, "Показать версию dockertrim и выйти")
	fs.BoolVar(versionFlag, "v", false, "Показать версию (сокращение для --version)")

	idleHours := fs.Float64("idle-hours", 2.0, "Порог времени в часах для детекта простаивающих контейнеров")
	idleCPU := fs.Float64("idle-cpu", 0.1, "Порог CPU% для детекта простаивающих контейнеров")

	fs.Usage = func() {
		fmt.Fprintf(stderr, "🐳 dockertrim %s — CLI/TUI-утилита для ресурсной гигиены Docker\n\n", version)
		fmt.Fprintf(stderr, "Использование:\n")
		fmt.Fprintf(stderr, "  dockertrim [опции]\n\n")
		fmt.Fprintf(stderr, "Опции:\n")
		fs.PrintDefaults()
		fmt.Fprintf(stderr, "\nКонфигурация:\n")
		fmt.Fprintf(stderr, "  Поддерживается .dockertrim.json в текущей или домашней директории\n")
		fmt.Fprintf(stderr, "  (idle_hours, idle_cpu, ignored_projects, ignored_containers).\n")
		fmt.Fprintf(stderr, "\nГорячие клавиши в TUI:\n")
		fmt.Fprintf(stderr, "  Tab / 1, 2      Переключение между вкладками 'Контейнеры' и 'Диск'\n")
		fmt.Fprintf(stderr, "  ↑ / ↓ / j / k   Навигация по списку и прокрутка просмотра\n")
		fmt.Fprintf(stderr, "  / / f           Живой поиск / фильтр (Все, Активные, Idle, OOM/Leak)\n")
		fmt.Fprintf(stderr, "  Space / v / a   Выбрать строку / выбрать все\n")
		fmt.Fprintf(stderr, "  I               Выбрать все простаивающие (IDLE) контейнеры\n")
		fmt.Fprintf(stderr, "  S / s / P       Start / Stop / Stop всего Compose-проекта\n")
		fmt.Fprintf(stderr, "  p / r / x       Pause / Restart / Remove для выбранных\n")
		fmt.Fprintf(stderr, "  g               Добавить контейнер в игнор (.dockertrim.json)\n")
		fmt.Fprintf(stderr, "  l / i           Просмотр логов / инспекция контейнера\n")
		fmt.Fprintf(stderr, "  m / u / n       Сортировка по RAM, CPU или имени\n")
		fmt.Fprintf(stderr, "  Enter           Запустить очистку на вкладке Диска\n")
		fmt.Fprintf(stderr, "  R               Принудительно обновить данные\n")
		fmt.Fprintf(stderr, "  q / Ctrl+C      Выход\n")
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cli.ConfigureColor(*noColorFlag)

	if *versionFlag {
		fmt.Fprintf(stdout, "dockertrim %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return 0
	}

	_ = logger.Init(*logFileFlag)
	defer logger.Close()
	logger.Info("Starting dockertrim %s (summary=%v, json=%v, demo=%v, prune-safe=%v, dry-run=%v)",
		version, *summaryFlag, *jsonFlag, *demoFlag, *pruneSafeFlag, *dryRunFlag)

	// Load configuration from explicit --config or default discovery
	var (
		appCfg  analyzer.AppConfig
		cfgPath string
		cfgErr  error
	)
	if *configFlag != "" {
		cfgPath = *configFlag
		appCfg, cfgErr = analyzer.LoadAppConfigFromPath(*configFlag)
		if cfgErr != nil {
			fmt.Fprintf(stderr, "❌ Ошибка чтения конфигурации %s: %v\n", *configFlag, cfgErr)
			return 2
		}
		logger.Info("Loaded explicit configuration from %s", cfgPath)
	} else {
		appCfg, cfgPath, cfgErr = analyzer.LoadAppConfigWithSource()
		if cfgErr != nil {
			logger.Warn("Failed to parse config %s: %v (using defaults)", cfgPath, cfgErr)
		} else if cfgPath != "" {
			logger.Info("Loaded configuration from %s", cfgPath)
		}
	}

	visitedFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visitedFlags[f.Name] = true
	})

	if visitedFlags["idle-hours"] {
		if *idleHours <= 0 {
			fmt.Fprintf(stderr, "❌ Некорректное значение --idle-hours=%.2f: должно быть > 0\n", *idleHours)
			return 2
		}
		appCfg.IdleHours = *idleHours
	}
	if visitedFlags["idle-cpu"] {
		if *idleCPU < 0 {
			fmt.Fprintf(stderr, "❌ Некорректное значение --idle-cpu=%.2f: должно быть >= 0\n", *idleCPU)
			return 2
		}
		appCfg.IdleCPU = *idleCPU
	}

	idleCfg := appCfg.ToIdleConfig()
	oomCfg := analyzer.DefaultOOMConfig()

	// Demo mode without Docker
	if *demoFlag {
		return runDemoMode(idleCfg, oomCfg, cfgPath, *summaryFlag, *jsonFlag, *pruneSafeFlag || *dryRunFlag, *dryRunFlag, stdout, stderr)
	}

	nonInteractive := *summaryFlag || *jsonFlag || *pruneSafeFlag || *dryRunFlag

	// Initialize Docker Service
	svc, dockerErr := docker.NewDockerService()
	if dockerErr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if pingErr := svc.Ping(ctx); pingErr != nil {
			dockerErr = pingErr
			_ = svc.Close()
			svc = nil
		}
		cancel()
	}

	if dockerErr != nil {
		if nonInteractive {
			fmt.Fprintf(stderr, "❌ Docker Daemon не доступен: %v\n", dockerErr)
			fmt.Fprintf(stderr, "💡 %s\n", dockerHintForOS())
			return 1
		}

		fmt.Fprintln(stdout, "⚠️  Внимание: Docker Daemon в данный момент недоступен.")
		fmt.Fprintf(stdout, "   Ошибка: %v\n", dockerErr)
		fmt.Fprintf(stdout, "   💡 %s\n\n", dockerHintForOS())
		fmt.Fprintln(stdout, "💡 Запустить dockertrim в ДЕМОНСТРАЦИОННОМ режиме с тестовыми контейнерами?")
		fmt.Fprint(stdout, "   Нажмите [Y] / [Enter] для Демо-режима или любую другую клавишу для выхода: ")

		reader := bufio.NewReader(stdin)
		line, readErr := reader.ReadString('\n')
		response := strings.ToLower(strings.TrimSpace(line))
		if (readErr == nil || (errors.Is(readErr, io.EOF) && len(line) > 0)) &&
			(response == "" || response == "y" || response == "yes" || response == "д" || response == "да") {
			return runDemoMode(idleCfg, oomCfg, cfgPath, false, false, false, false, stdout, stderr)
		}
		pauseIfWindowsInteractive()
		return 1
	}
	defer svc.Close()

	// Non-interactive safe prune / dry-run mode
	if *pruneSafeFlag || *dryRunFlag {
		return runPruneSafeCLI(svc, *dryRunFlag, *jsonFlag, stdout, stderr)
	}

	// One-shot CLI summary/json modes
	if *summaryFlag || *jsonFlag {
		ctxCollect, cancelCollect := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancelCollect()

		var hostTotal, hostUsed uint64
		if v, err := mem.VirtualMemory(); err == nil {
			hostTotal = v.Total
			hostUsed = v.Used
		}

		daemonMem := svc.DaemonMemTotal()
		effectiveRAM, _ := analyzer.EffectiveMemoryPool(hostTotal, daemonMem)

		containers, err := svc.ListContainers(ctxCollect)
		if err != nil {
			fmt.Fprintf(stderr, "❌ Ошибка получения списка контейнеров: %v\n", err)
			return 1
		}

		containers = svc.EnrichContainerMetrics(ctxCollect, containers, effectiveRAM)
		now := time.Now()
		for i := range containers {
			analyzer.AnalyzeIdle(&containers[i], idleCfg, now)
			analyzer.AnalyzeMemory(&containers[i], effectiveRAM, oomCfg)
		}

		disk, err := svc.AuditDiskSpace(ctxCollect)
		if err != nil {
			fmt.Fprintf(stderr, "❌ Ошибка аудита диска Docker: %v\n", err)
			return 1
		}

		report := analyzer.BuildSystemReport(containers, disk, hostTotal, hostUsed, idleCfg, oomCfg)
		report.DockerVMRAM = daemonMem

		if *jsonFlag {
			if err := cli.WriteJSON(stdout, report); err != nil {
				fmt.Fprintf(stderr, "❌ Ошибка сериализации JSON: %v\n", err)
				return 1
			}
			return 0
		}

		cli.WriteSummary(stdout, report)
		return 0
	}

	// Interactive TUI Mode
	model := tui.NewModelWithConfig(svc, idleCfg, oomCfg, cfgPath, false)
	p := tea.NewProgram(model, tea.WithAltScreen())

	if _, err := p.Run(); err != nil {
		fmt.Fprintf(stderr, "❌ Ошибка работы TUI: %v\n", err)
		pauseIfWindowsInteractive()
		return 1
	}

	return 0
}

type cliPruneOutput struct {
	DryRun              bool                 `json:"dry_run"`
	TotalReclaimedBytes uint64               `json:"total_reclaimed_bytes"`
	Reports             []docker.PruneReport `json:"reports"`
}

func runPruneSafeCLI(svc *docker.DockerService, dryRun, jsonOutput bool, stdout, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	if dryRun {
		disk, err := svc.AuditDiskSpace(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "❌ Ошибка аудита диска Docker: %v\n", err)
			return 1
		}
		var reports []docker.PruneReport
		var total uint64
		for _, it := range disk.Items {
			if it.Risk == analyzer.RiskSafe {
				size := uint64(0)
				if it.Size > 0 {
					size = uint64(it.Size)
				}
				total += size
				reports = append(reports, docker.PruneReport{
					Category:       it.Category,
					SpaceReclaimed: size,
				})
			}
		}
		return printPruneCLIOutput(cliPruneOutput{DryRun: true, TotalReclaimedBytes: total, Reports: reports}, jsonOutput, stdout, stderr)
	}

	reports, total := svc.PruneSafe(ctx)
	return printPruneCLIOutput(cliPruneOutput{DryRun: false, TotalReclaimedBytes: total, Reports: reports}, jsonOutput, stdout, stderr)
}

func printPruneCLIOutput(out cliPruneOutput, jsonOutput bool, stdout, stderr io.Writer) int {
	if jsonOutput {
		if err := cli.WriteJSON(stdout, out); err != nil {
			fmt.Fprintf(stderr, "❌ Ошибка сериализации JSON: %v\n", err)
			return 1
		}
		return 0
	}

	if out.DryRun {
		fmt.Fprintln(stdout, "🧪 [DRY-RUN] План безопасной очистки (тома и именованные образы НЕ затрагиваются):")
	} else {
		fmt.Fprintln(stdout, "🧹 Безопасная очистка Docker (SAFE категории):")
	}
	errCount := 0
	for _, r := range out.Reports {
		if r.Error != nil || r.ErrorText != "" {
			errCount++
			fmt.Fprintf(stdout, "  ❌ %s Ошибка: %s\n", cli.PadRight(r.Category, 22), r.ErrorText)
		} else if out.DryRun {
			fmt.Fprintf(stdout, "  • %s к освобождению: %s\n", cli.PadRight(r.Category, 22), cli.FormatBytes(r.SpaceReclaimed))
		} else {
			fmt.Fprintf(stdout, "  ✅ %s освобождено: %s (удалено объектов: %d)\n",
				cli.PadRight(r.Category, 22), cli.FormatBytes(r.SpaceReclaimed), r.ItemsDeleted)
		}
	}
	if out.DryRun {
		fmt.Fprintf(stdout, "\nИтого можно безопасно освободить: %s\n", cli.FormatBytes(out.TotalReclaimedBytes))
		return 0
	}
	fmt.Fprintf(stdout, "\n🎉 Всего освобождено: %s (журнал: %s)\n", cli.FormatBytes(out.TotalReclaimedBytes), logger.GetLogPath())
	if errCount > 0 && out.TotalReclaimedBytes == 0 {
		return 1
	}
	return 0
}

func runDemoMode(idleCfg analyzer.IdleConfig, oomCfg analyzer.OOMConfig, cfgPath string, summary, jsonOutput, pruneSafe, dryRun bool, stdout, stderr io.Writer) int {
	var hostTotal, hostUsed uint64
	if v, err := mem.VirtualMemory(); err == nil {
		hostTotal = v.Total
		hostUsed = v.Used
	} else {
		hostTotal = 16 * 1024 * 1024 * 1024
		hostUsed = 8 * 1024 * 1024 * 1024
	}

	containers, disk := docker.GenerateMockData(idleCfg, oomCfg, hostTotal)
	report := analyzer.BuildSystemReport(containers, disk, hostTotal, hostUsed, idleCfg, oomCfg)

	if pruneSafe {
		var reports []docker.PruneReport
		var total uint64
		for _, it := range disk.Items {
			if it.Risk == analyzer.RiskSafe {
				size := uint64(0)
				if it.Size > 0 {
					size = uint64(it.Size)
				}
				total += size
				reports = append(reports, docker.PruneReport{
					Category:       it.Category,
					SpaceReclaimed: size,
				})
			}
		}
		return printPruneCLIOutput(cliPruneOutput{DryRun: dryRun, TotalReclaimedBytes: total, Reports: reports}, jsonOutput, stdout, stderr)
	}

	if jsonOutput {
		if err := cli.WriteJSON(stdout, report); err != nil {
			fmt.Fprintf(stderr, "❌ Ошибка JSON: %v\n", err)
			return 1
		}
		return 0
	}

	if summary {
		cli.WriteSummary(stdout, report)
		return 0
	}

	model := tui.NewModelWithConfig(nil, idleCfg, oomCfg, cfgPath, true)
	p := tea.NewProgram(model, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(stderr, "❌ Ошибка TUI: %v\n", err)
		pauseIfWindowsInteractive()
		return 1
	}
	return 0
}
