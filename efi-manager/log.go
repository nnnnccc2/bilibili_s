//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"
)

const buildVersion = "v2.3"

var logPath = resolveLogPath()

func resolveLogPath() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "EFIManager", "startup.log")
}

func logLine(format string, args ...any) {
	func() {
		defer func() { recover() }()
		if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
			return
		}
		file, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		defer file.Close()
		fmt.Fprintf(file, "%s  %s\r\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
	}()
}

func logPanic(where string, value any) {
	logLine("PANIC [%s] %v", where, value)
	logLine("%s", string(debug.Stack()))
}
