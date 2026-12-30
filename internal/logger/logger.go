package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const maxLogSizeBytes = 5 * 1024 * 1024

var (
	logMutex   sync.Mutex
	logFile    *os.File
	logPath    string
	initFailed bool
)

// DefaultLogPath returns the OS cache directory path for dockertrim.log
// so running dockertrim never pollutes the user's current working directory.
func DefaultLogPath() string {
	if cacheDir, err := os.UserCacheDir(); err == nil && cacheDir != "" {
		return filepath.Join(cacheDir, "dockertrim", "dockertrim.log")
	}
	return filepath.Join(os.TempDir(), "dockertrim.log")
}

// Init initializes the logger file (defaulting to DefaultLogPath(),
// falling back to the OS temp directory if the target path is not writable).
func Init(customPath string) error {
	logMutex.Lock()
	defer logMutex.Unlock()
	return initLocked(customPath)
}

func initLocked(customPath string) error {
	if logFile != nil {
		_ = logFile.Sync()
		_ = logFile.Close()
		logFile = nil
	}
	initFailed = false

	if customPath == "" {
		customPath = DefaultLogPath()
	}

	f, resolvedPath, err := openLogFile(customPath)
	if err != nil {
		fallback := filepath.Join(os.TempDir(), "dockertrim.log")
		if fallback != customPath {
			f, resolvedPath, err = openLogFile(fallback)
		}
		if err != nil {
			initFailed = true
			return err
		}
	}

	logPath = resolvedPath
	logFile = f

	writeLocked("INFO", fmt.Sprintf("=== dockertrim session started at %s ===", time.Now().Format(time.RFC3339)))
	return nil
}

func openLogFile(path string) (*os.File, string, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return nil, "", err
		}
	}

	// Rotate log file if > 5MB to avoid disk bloat
	if fi, err := os.Stat(path); err == nil && fi.Size() > maxLogSizeBytes {
		_ = os.Rename(path, path+".old")
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, "", err
	}
	return f, path, nil
}

func writeLocked(level, msg string) {
	if logFile == nil {
		if initFailed {
			return
		}
		if err := initLocked(""); err != nil {
			return
		}
	}
	timestamp := time.Now().Format("2006-01-02 15:04:05.000")
	line := fmt.Sprintf("[%s] [%s] %s\n", timestamp, level, msg)
	_, _ = logFile.WriteString(line)
	if level == "ERROR" {
		_ = logFile.Sync()
	}
}

// Info logs an informational message.
func Info(format string, args ...any) {
	logMutex.Lock()
	defer logMutex.Unlock()
	writeLocked("INFO", fmt.Sprintf(format, args...))
}

// Warn logs a warning message.
func Warn(format string, args ...any) {
	logMutex.Lock()
	defer logMutex.Unlock()
	writeLocked("WARN", fmt.Sprintf(format, args...))
}

// Error logs an error message.
func Error(format string, args ...any) {
	logMutex.Lock()
	defer logMutex.Unlock()
	writeLocked("ERROR", fmt.Sprintf(format, args...))
}

// GetLogPath returns the absolute path of the current log file.
func GetLogPath() string {
	logMutex.Lock()
	path := logPath
	logMutex.Unlock()

	if path == "" {
		path = DefaultLogPath()
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	return abs
}

// Close flushes and closes the logger file.
func Close() {
	logMutex.Lock()
	defer logMutex.Unlock()
	if logFile != nil {
		_ = logFile.Sync()
		_ = logFile.Close()
		logFile = nil
	}
	initFailed = false
}
