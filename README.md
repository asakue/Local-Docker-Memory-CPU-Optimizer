# 🐳 dockertrim (Local Docker Memory & CPU Optimizer)

[![Release](https://img.shields.io/github/v/release/asakue/Local-Docker-Memory-CPU-Optimizer?color=00D7D7&logo=github)](https://github.com/asakue/Local-Docker-Memory-CPU-Optimizer/releases)
[![CI](https://github.com/asakue/Local-Docker-Memory-CPU-Optimizer/actions/workflows/ci.yml/badge.svg)](https://github.com/asakue/Local-Docker-Memory-CPU-Optimizer/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white)](https://golang.org)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
[![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20Linux%20%7C%20macOS-7D56F4)]()

> **Легковесная CLI/TUI-утилита для ресурсной гигиены Docker на локальной машине.**  
> Обнаруживает забытые фоновые контейнеры («зомби»), утечки оперативной памяти и позволяет безопасно освобождать дисковое пространство без риска повредить локальные базы данных.

[📥 **Скачать готовые сборки для Windows и Linux (Latest Release)**](https://github.com/asakue/Local-Docker-Memory-CPU-Optimizer/releases/latest)

---

## ⚡ Преимущества перед `docker stats` и Docker Desktop

| Функция | `docker stats` | Docker Desktop | `dockertrim` |
|---|:---:|:---:|:---:|
| **Потребление ресурсов** | ~10 MB | 8–16 GB RAM | **~15 MB RAM (быстрый статический бинарник)** |
| **Группировка по Docker-Compose** | ❌ Нет | ⚠️ Базовая | **✅ Да (автоматически по лейблам проектов)** |
| **Детект "Idle / Stale" сервисов** | ❌ Нет | ❌ Нет | **✅ Да (подсветка контейнеров с 0% CPU и утечкой RAM)** |
| **Предупреждения OOM-Limit** | ❌ Нет | ❌ Нет | **✅ Да (желтый >80%, красный критический >90%)** |
| **Аудит Reclaimable Space** | ❌ Нет | ⚠️ Общий объем | **✅ Да (разделение на Safe / Caution / Dangerous)** |
| **Защита баз данных (Volumes)** | ❌ Нет | ❌ Нет | **✅ Да (тома исключены по умолчанию, двойное подтверждение)** |
| **Пакетные действия (Multi-select)** | ❌ Нет | ⚠️ Медленно мышью | **✅ Да (`Space` / `v` + `s`, `p`, `r`, `x`)** |

---

## 🚀 Установка и сборка

### Готовые бинарники
Скачайте подходящий файл со страницы [Releases](https://github.com/asakue/Local-Docker-Memory-CPU-Optimizer/releases/latest):
- **Windows (x64):** `dockertrim-windows-amd64.exe`
- **Windows (ARM64):** `dockertrim-windows-arm64.exe`
- **Linux (x64):** `dockertrim-linux-amd64` (`chmod +x dockertrim-linux-amd64`)
- **Linux (ARM64):** `dockertrim-linux-arm64` (`chmod +x dockertrim-linux-arm64`)

### Сборка из исходников
Требуется Go 1.27+:

```bash
git clone https://github.com/asakue/Local-Docker-Memory-CPU-Optimizer.git
cd Local-Docker-Memory-CPU-Optimizer
make build
```

---

## 🖥️ Быстрый старт

### 1. Интерактивный TUI-режим (по умолчанию)
```bash
# Linux / macOS
./dockertrim

# Windows
.\dockertrim.exe
```
Открывает полноэкранный терминальный дашборд с быстрым обновлением метрик каждые 2 секунды (с кэшированием метаданных и `ContainerStatsOneShot`).

### 2. Разовый отчет анализа без TUI (`--summary` / `-s`)
```bash
./dockertrim --summary
```
Выводит структурированный аудит в консоль с цветовой подсветкой (удобно перед запуском IDE или в CI/скриптах).

### 3. Экспорт в JSON (`--json` / `-j`)
```bash
./dockertrim --json
```

### 4. Демо-режим (`--demo` / `-d`)
Для демонстрации интерфейса или тестирования без запущенного Docker:
```bash
./dockertrim --demo
```

### 5. Версия (`--version` / `-v`)
```bash
./dockertrim --version
```

---

## ⚙️ Конфигурация (`.dockertrim.json`)

Вы можете создать `.dockertrim.json` в текущей или домашней директории (`~/.dockertrim.json`), чтобы задать пороги и исключения по умолчанию:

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

### Навигация и выбор
- `Tab` или `1`, `2` — переключение между вкладками **«1. Контейнеры»** и **«2. Диск и очистка»**
- `↑` / `↓` или `k` / `j` — навигация по списку и прокрутка в окнах просмотра (`PgUp`/`PgDn` также работают)
- `Space` или `v` — выбор / снятие выбора строки (чекбокс)
- `a` — выбрать все / снять выбор со всех

### Управление контейнерами (Вкладка 1)
- `s` — **Stop** (остановить выбранные контейнеры)
- `p` — **Pause / Unpause** (поставить на паузу процессы внутри контейнера, освобождая 100% CPU без сброса стейта)
- `r` — **Restart** (перезапустить контейнеры)
- `x` — **Remove** (удалить контейнеры с модальным подтверждением)
- `l` — **Logs** (асинхронный просмотр последних логов контейнера с прокруткой)
- `i` — **Inspect** (инспекция портов, томов, IP и переменных окружения с маскировкой секретов)
- `m` — сортировка по потреблению **RAM** (по убыванию)
- `u` — сортировка по **CPU%**
- `n` — сортировка по **имени**

### Аудит и очистка диска (Вкладка 2)
- `Space` — переключить флажок категории (кэш сборок, безымянные слои, тома)
- `Enter` — запустить безопасную очистку выбранных категорий
- `c` — быстрый переход к аудиту диска из любой вкладки

### Общие
- `y` / `Enter` — подтвердить действие в модальном окне
- `Esc` / `n` — отменить модальное окно
- `R` — принудительно перечитать все метрики и аудит диска из Docker Daemon
- `q` / `Ctrl+C` — выход из утилиты

---

## 🛡️ Политика безопасности данных (Zero-Accident Design)

`dockertrim` создан для того, чтобы разработчики перестали бояться разрушительных последствий слепого `docker system prune -a`:

1. **Уровень 1 (Безопасно - SAFE)**:
   - **Docker Build Cache (BuildKit)** — кэши промежуточных шагов сборки (часто занимают 10–30 ГБ). Удаление не влияет на данные.
   - **Dangling Images** — безымянные промежуточные слои `<none>:<none>`.
   - **Stopped Containers** — временные контейнеры, завершившие работу.
   *Эти пункты выбраны по умолчанию для мгновенной очистки.*

2. **Уровень 2 (Осторожно - CAUTION)**:
   - **Unused Tagged Images** — скачанные именованные образы без запущенных контейнеров. Не выбраны по умолчанию.

3. **Уровень 3 (Опасно: Тома - DANGEROUS)**:
   - **Unused Volumes** — неиспользуемые тома. **Строго защищены** от случайного удаления: отключены по умолчанию, требуют ручной отметки чекбоксом и **двойного подтверждения** (Шаг 1/2 и Шаг 2/2), чтобы не стереть локальные базы данных.
