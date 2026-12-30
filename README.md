# 🐳 dockertrim (Local Docker Memory & CPU Optimizer)

[![Release](https://img.shields.io/github/v/release/asakue/Local-Docker-Memory-CPU-Optimizer?color=00D7D7&logo=github)](https://github.com/asakue/Local-Docker-Memory-CPU-Optimizer/releases)
[![CI](https://github.com/asakue/Local-Docker-Memory-CPU-Optimizer/actions/workflows/ci.yml/badge.svg)](https://github.com/asakue/Local-Docker-Memory-CPU-Optimizer/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white)](https://golang.org)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
[![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20Linux%20%7C%20macOS-7D56F4)]()

> **Легковесная CLI/TUI-утилита для ресурсной гигиены Docker на локальной машине.**  
> Обнаруживает забытые фоновые контейнеры («зомби»), реальные утечки оперативной памяти по тренду роста (со спарклайнами) и позволяет безопасно освобождать дисковое пространство без риска повредить локальные базы данных.

[📥 **Скачать готовые сборки для Windows и Linux (Latest Release)**](https://github.com/asakue/Local-Docker-Memory-CPU-Optimizer/releases/latest)

---

## ⚡ Преимущества перед `docker stats` и Docker Desktop

| Функция | `docker stats` | Docker Desktop | `dockertrim` |
|---|:---:|:---:|:---:|
| **Потребление ресурсов** | ~10 MB | 8–16 GB RAM | **~15 MB RAM (быстрый статический бинарник)** |
| **Группировка по Docker-Compose** | ❌ Нет | ⚠️ Базовая | **✅ Да (автоматически + стоп всего проекта `P`)** |
| **Детект Idle / Stale по дельте сети** | ❌ Нет | ❌ Нет | **✅ Да (выбор всех Idle одной клавишей `I`)** |
| **Детект утечек RAM (тренд + спарклайн)** | ❌ Нет | ❌ Нет | **✅ Да (кольцевой буфер + скорость `MB/m` + `▁▂▃▄▅▆▇`)** |
| **Предупреждения OOM & Docker VM RAM** | ❌ Нет | ❌ Нет | **✅ Да (`>80%` / `>90%` лимита + учет WSL2 VM RAM)** |
| **Аудит Reclaimable Space** | ❌ Нет | ⚠️ Общий объем | **✅ Да (Safe / Caution / Dangerous + `--prune-safe`)** |
| **Защита баз данных (Volumes)** | ❌ Нет | ❌ Нет | **✅ Да (исключены по умолчанию, двойное подтверждение)** |
| **Поиск, фильтры и пакетные действия** | ❌ Нет | ⚠️ Медленно мышью | **✅ Да (`/` поиск, `f` фильтры, `Space` + `S/s/p/r/x`)** |

---

## 🚀 Установка и сборка

### Готовые бинарники
Скачайте подходящий файл со страницы [Releases](https://github.com/asakue/Local-Docker-Memory-CPU-Optimizer/releases/latest):
- **Windows (x64 / ARM64):** `dockertrim-windows-amd64.exe` / `dockertrim-windows-arm64.exe`
- **Linux (x64 / ARM64):** `dockertrim-linux-amd64` / `dockertrim-linux-arm64` (`chmod +x dockertrim-linux-amd64`)
- **macOS (Apple Silicon / Intel):** `dockertrim-darwin-arm64` / `dockertrim-darwin-amd64`

### Сборка из исходников
Требуется Go 1.27+:

```bash
git clone https://github.com/asakue/Local-Docker-Memory-CPU-Optimizer.git
cd Local-Docker-Memory-CPU-Optimizer
make build
```

---

## 🖥️ Быстрый старт и CLI-режимы

```bash
# 1. Интерактивный TUI-дашборд (по умолчанию)
./dockertrim

# 2. Краткий отчет в консоль (или без цветов для CI)
./dockertrim --summary
./dockertrim --summary --no-color

# 3. Экспорт полного отчета в JSON
./dockertrim --json

# 4. Безопасная очистка из CLI (только Build Cache, Dangling Images, Stopped Containers)
./dockertrim --prune-safe --dry-run   # предпросмотр без удаления
./dockertrim --prune-safe             # выполнить безопасную очистку
./dockertrim --prune-safe --json      # JSON-отчет для скриптов/cron

# 5. Демо-режим (без запущенного Docker) и версия
./dockertrim --demo
./dockertrim --version
```

Также поддерживаются `--config <path>`, `--log-file <path>`, `--idle-hours`, `--idle-cpu` и переменная окружения `NO_COLOR`. По умолчанию журнал пишется в системную кэш-директорию (`~/.cache/dockertrim/dockertrim.log` на Linux, `%LocalAppData%\dockertrim\dockertrim.log` на Windows), не засоряя текущую папку.

---

## ⚙️ Конфигурация (`.dockertrim.json`)

Создайте `.dockertrim.json` в текущей или домашней директории (`~/.dockertrim.json`), либо добавляйте контейнеры в исключения прямо из TUI клавишей `g`:

```json
{
  "idle_hours": 2.0,
  "idle_cpu": 0.1,
  "ignored_projects": ["infra-keepalive"],
  "ignored_containers": ["shared-postgres"]
}
```

Явные CLI-флаги (`--idle-hours`, `--idle-cpu`) имеют приоритет над файлом конфигурации.

---

## ⌨️ Горячие клавиши (Keybindings)

### Навигация, поиск и выбор
- `Tab` или `1`, `2` — переключение между вкладками **«1. Контейнеры»** и **«2. Диск и очистка»**
- `↑` / `↓` или `k` / `j` — навигация по списку и прокрутка в окнах просмотра (`Space`/`PgDn`/`PgUp`)
- `/` — живой поиск по имени контейнера, проекту или образу (`Enter` — применить, `Esc` — сбросить)
- `f` — переключение фильтра (`Все` → `Активные` → `Только Idle` → `OOM / Leak`)
- `Space` или `v` — выбор / снятие выбора строки
- `a` — выбрать все видимые / снять выбор
- `I` — мгновенно выбрать все простаивающие (**IDLE**) контейнеры

### Управление контейнерами (Вкладка 1)
- `S` — **Start** (запустить остановленные контейнеры)
- `s` — **Stop** (остановить выбранные контейнеры)
- `P` — **Stop Compose Project** (остановить все активные контейнеры текущего Docker Compose проекта)
- `p` — **Pause / Unpause** (поставить на паузу процессы внутри контейнера, освобождая 100% CPU без сброса стейта)
- `r` — **Restart** (перезапустить контейнеры)
- `x` — **Remove** (удалить контейнеры с подтверждением)
- `g` — добавить контейнер в список исключений Idle (`.dockertrim.json`)
- `l` — **Logs** (асинхронный просмотр последних логов с прокруткой)
- `i` — **Inspect** (инспекция портов, томов, IP и переменных окружения с маскировкой секретов)
- `m` / `u` / `n` — сортировка по **RAM**, **CPU%** или **имени**

### Аудит и очистка диска (Вкладка 2)
- `Space` — переключить флажок категории
- `Enter` — запустить очистку выбранных категорий (двойное подтверждение для `Unused Volumes`)
- `c` — быстрый переход к аудиту диска из любой вкладки

### Общие
- `y` / `Enter` — подтвердить действие в модальном окне
- `Esc` / `n` — отменить модальное окно или сбросить фильтр/поиск
- `R` — принудительно перечитать все метрики и аудит диска
- `q` / `Ctrl+C` — выход

---

## 🛡️ Политика безопасности данных (Zero-Accident Design)

1. **Уровень 1 (Безопасно — SAFE):** Docker Build Cache (BuildKit), Dangling Images (`<none>:<none>`), Stopped Containers. Выбраны по умолчанию и очищаются флагом `--prune-safe`.
2. **Уровень 2 (Осторожно — CAUTION):** Unused Tagged Images. Не выбраны по умолчанию.
3. **Уровень 3 (Опасно: Тома — DANGEROUS):** Unused Volumes. Исключены по умолчанию, никогда не удаляются через `--prune-safe` и требуют **двойного подтверждения** (Шаг 1/2 → Шаг 2/2) в TUI.
