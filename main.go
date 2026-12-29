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
	os.Exit(run())
}

func run() int {
	summaryFlag := flag.Bool("summary", false, "Вывести краткий текстовый отчет анализа без запуска TUI")
	flag.BoolVar(summaryFlag, "s", false, "Вывести краткий текстовый отчет (сокращение для --summary)")

	jsonFlag := flag.Bool("json", false, "Вывести отчет анализа в формате JSON")
	flag.BoolVar(jsonFlag, "j", false, "Вывести отчет в JSON (сокращение для --json)")

	demoFlag := flag.Bool("demo", false, "Демонстрационный режим с тестовыми данными (без реального Docker)")
	flag.BoolVar(demoFlag, "d", false, "Демо-режим (сокращение для --demo)")

	versionFlag := flag.Bool("version", false, "Показать версию dockertrim и выйти")
	flag.BoolVar(versionFlag, "v", false, "Показать версию (сокращение для --version)")

	idleHours := flag.Float64("idle-hours", 2.0, "Порог времени в часах для детекта простаивающих контейнеров")
	idleCPU := flag.Float64("idle-cpu", 0.1, "Порог CPU% для детекта простаивающих контейнеров")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "🐳 dockertrim %s — CLI/TUI-утилита для ресурсной гигиены Docker\n\n", version)
		fmt.Fprintf(os.Stderr, "Использование:\n")
		fmt.Fprintf(os.Stderr, "  dockertrim [опции]\n\n")
		fmt.Fprintf(os.Stderr, "Опции:\n")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nКонфигурация:\n")
		fmt.Fprintf(os.Stderr, "  Поддерживается файл .dockertrim.json в текущей или домашней директории\n")
		fmt.Fprintf(os.Stderr, "  (idle_hours, idle_cpu, ignored_projects, ignored_containers).\n")
		fmt.Fprintf(os.Stderr, "\nГорячие клавиши в TUI:\n")
		fmt.Fprintf(os.Stderr, "  Tab / 1, 2      Переключение между вкладками 'Контейнеры' и 'Диск'\n")
		fmt.Fprintf(os.Stderr, "  ↑ / ↓ / j / k   Навигация по списку и прокрутка просмотра\n")
		fmt.Fprintf(os.Stderr, "  Space / v       Выбрать / снять выбор строки\n")
		fmt.Fprintf(os.Stderr, "  a               Выбрать все / снять со всех\n")
		fmt.Fprintf(os.Stderr, "  s / p / r / x   Stop / Pause / Restart / Remove для выбранных\n")
		fmt.Fprintf(os.Stderr, "  l / i           Просмотр логов / инспекция контейнера\n")
		fmt.Fprintf(os.Stderr, "  m / u / n       Сортировка по RAM, CPU или имени\n")
		fmt.Fprintf(os.Stderr, "  Enter           Запустить очистку на вкладке Диска\n")
		fmt.Fprintf(os.Stderr, "  R               Принудительно обновить данные\n")
		fmt.Fprintf(os.Stderr, "  q / Ctrl+C      Выход\n")
	}

	flag.Parse()

	if *versionFlag {
		fmt.Printf("dockertrim %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return 0
	}

	_ = logger.Init("dockertrim.log")
	defer logger.Close()
	logger.Info("Starting dockertrim %s (summary=%v, json=%v, demo=%v)", version, *summaryFlag, *jsonFlag, *demoFlag)

	// Load .dockertrim.json config and allow explicit CLI flags to override it
	appCfg, cfgPath, cfgErr := analyzer.LoadAppConfigWithSource()
	if cfgErr != nil {
		logger.Warn("Failed to parse config %s: %v (using defaults)", cfgPath, cfgErr)
	} else if cfgPath != "" {
		logger.Info("Loaded configuration from %s", cfgPath)
	}

	visitedFlags := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) {
		visitedFlags[f.Name] = true
	})

	if visitedFlags["idle-hours"] {
		if *idleHours <= 0 {
			fmt.Fprintf(os.Stderr, "❌ Некорректное значение --idle-hours=%.2f: должно быть > 0\n", *idleHours)
			return 2
		}
		appCfg.IdleHours = *idleHours
	}
	if visitedFlags["idle-cpu"] {
		if *idleCPU < 0 {
			fmt.Fprintf(os.Stderr, "❌ Некорректное значение --idle-cpu=%.2f: должно быть >= 0\n", *idleCPU)
			return 2
		}
		appCfg.IdleCPU = *idleCPU
	}

	idleCfg := appCfg.ToIdleConfig()
	oomCfg := analyzer.DefaultOOMConfig()

	// Demo mode without Docker
	if *demoFlag {
		return runDemoMode(idleCfg, oomCfg, *summaryFlag, *jsonFlag)
	}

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
		if *summaryFlag || *jsonFlag {
			fmt.Fprintf(os.Stderr, "❌ Docker Daemon не доступен: %v\n", dockerErr)
			fmt.Fprintf(os.Stderr, "💡 %s\n", dockerHintForOS())
			return 1
		}

		// When in interactive mode and Docker is offline, offer Demo mode
		fmt.Println("⚠️  Внимание: Docker Daemon в данный момент недоступен.")
		fmt.Printf("   Ошибка: %v\n", dockerErr)
		fmt.Printf("   💡 %s\n\n", dockerHintForOS())
		fmt.Println("💡 Запустить dockertrim в ДЕМОНСТРАЦИОННОМ режиме с тестовыми контейнерами?")
		fmt.Print("   Нажмите [Y] / [Enter] для Демо-режима или любую другую клавишу для выхода: ")

		reader := bufio.NewReader(os.Stdin)
		line, readErr := reader.ReadString('\n')
		response := strings.ToLower(strings.TrimSpace(line))
		if (readErr == nil || (errors.Is(readErr, io.EOF) && len(line) > 0)) &&
			(response == "" || response == "y" || response == "yes" || response == "д" || response == "да") {
			return runDemoMode(idleCfg, oomCfg, false, false)
		}
		pauseIfWindowsInteractive()
		return 1
	}
	defer svc.Close()

	// One-shot CLI modes
	if *summaryFlag || *jsonFlag {
		ctxCollect, cancelCollect := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancelCollect()

		var hostTotal, hostUsed uint64
		if v, err := mem.VirtualMemory(); err == nil {
			hostTotal = v.Total
			hostUsed = v.Used
		}

		containers, err := svc.ListContainers(ctxCollect)
		if err != nil {
			fmt.Fprintf(os.Stderr, "❌ Ошибка получения списка контейнеров: %v\n", err)
			return 1
		}

		containers = svc.EnrichContainerMetrics(ctxCollect, containers, hostTotal)
		now := time.Now()
		for i := range containers {
			analyzer.AnalyzeIdle(&containers[i], idleCfg, now)
			analyzer.AnalyzeMemory(&containers[i], hostTotal, oomCfg)
		}

		disk, err := svc.AuditDiskSpace(ctxCollect)
		if err != nil {
			fmt.Fprintf(os.Stderr, "❌ Ошибка аудита диска Docker: %v\n", err)
			return 1
		}

		report := analyzer.BuildSystemReport(containers, disk, hostTotal, hostUsed, idleCfg, oomCfg)

		if *jsonFlag {
			if err := cli.PrintJSON(report); err != nil {
				fmt.Fprintf(os.Stderr, "❌ Ошибка сериализации JSON: %v\n", err)
				return 1
			}
			return 0
		}

		cli.PrintSummary(report)
		return 0
	}

	// Interactive TUI Mode
	model := tui.NewModel(svc, idleCfg, oomCfg, false)
	p := tea.NewProgram(model, tea.WithAltScreen())

	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "❌ Ошибка работы TUI: %v\n", err)
		pauseIfWindowsInteractive()
		return 1
	}

	return 0
}

func runDemoMode(idleCfg analyzer.IdleConfig, oomCfg analyzer.OOMConfig, summary, jsonOutput bool) int {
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

	if jsonOutput {
		if err := cli.PrintJSON(report); err != nil {
			fmt.Fprintf(os.Stderr, "❌ Ошибка JSON: %v\n", err)
			return 1
		}
		return 0
	}

	if summary {
		cli.PrintSummary(report)
		return 0
	}

	model := tui.NewModel(nil, idleCfg, oomCfg, true)
	p := tea.NewProgram(model, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "❌ Ошибка TUI: %v\n", err)
		pauseIfWindowsInteractive()
		return 1
	}
	return 0
}
