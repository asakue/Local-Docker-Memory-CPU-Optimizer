package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"dockertrim/internal/analyzer"
	"dockertrim/internal/cli"
	"dockertrim/internal/docker"
	"dockertrim/internal/logger"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/shirou/gopsutil/v3/mem"
)

func tickCmd() tea.Cmd {
	return tea.Tick(2*time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m Model) loadDataCmd(includeDisk bool) tea.Cmd {
	seq := m.loadSeq
	isDemo := m.isDemo
	svc := m.dockerSvc
	tracker := m.memTracker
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

		daemonMem := svc.DaemonMemTotal()
		effectiveRAM, _ := analyzer.EffectiveMemoryPool(hostTotal, daemonMem)

		containers = svc.EnrichContainerMetrics(ctx, containers, effectiveRAM)
		now := time.Now()
		activeIDs := make(map[string]struct{}, len(containers))
		for i := range containers {
			activeIDs[containers[i].ID] = struct{}{}
			if containers[i].Status == "running" && containers[i].MemoryUsage > 0 {
				tracker.Record(containers[i].ID, containers[i].MemoryUsage, now)
			}
			tracker.AnalyzeLeak(&containers[i])
			analyzer.AnalyzeIdle(&containers[i], idleCfg, now)
			analyzer.AnalyzeMemory(&containers[i], effectiveRAM, oomCfg)
		}
		tracker.Prune(activeIDs)

		if !includeDisk {
			return dataLoadedMsg{
				seq:          seq,
				containers:   containers,
				diskIncluded: false,
				hostTotal:    hostTotal,
				hostUsed:     hostUsed,
				dockerVMRAM:  daemonMem,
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
				dockerVMRAM:  daemonMem,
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
			dockerVMRAM:  daemonMem,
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
			time.Sleep(500 * time.Millisecond)
			return buildDemoActionResult(modal, diskItems)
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
		case "start":
			okCount, errCount := runBatchContainerAction(ctx, modal.TargetIDs, svc.StartContainer)
			return actionDoneMsg{
				actionType:  "start",
				message:     formatBatchResult("Запущено контейнеров", okCount, len(modal.TargetIDs), errCount),
				isError:     okCount == 0 && len(modal.TargetIDs) > 0,
				refreshDisk: false,
			}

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
				msgText = fmt.Sprintf("Очистка завершена с предупреждениями (ошибок: %d, см. лог)", errCount)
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
	return fmt.Sprintf("%s: %d из %d (ошибок: %d, см. лог)", prefix, okCount, total, errCount)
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
