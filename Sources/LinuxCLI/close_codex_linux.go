package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type codexProcess struct {
	pid   int
	start string
}

func readCodexProcess(pid int, uid string) (codexProcess, bool, error) {
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	status, err := os.ReadFile(filepath.Join(dir, "status"))
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return codexProcess{}, false, nil
	}
	if err != nil {
		return codexProcess{}, false, err
	}
	isCodex, own := false, false
	for _, line := range strings.Split(string(status), "\n") {
		key, value, _ := strings.Cut(line, ":")
		switch key {
		case "Name":
			isCodex = strings.TrimSpace(value) == "codex"
		case "Uid":
			ids := strings.Fields(value)
			own = len(ids) >= 2 && ids[0] == uid && ids[1] == uid
		}
	}
	if !isCodex || !own {
		return codexProcess{}, false, nil
	}

	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if errors.Is(err, os.ErrNotExist) {
		return codexProcess{}, false, nil
	}
	if err != nil {
		return codexProcess{}, false, err
	}
	// The comm field may contain parentheses, so locate its final delimiter.
	end := strings.LastIndexByte(string(stat), ')')
	if end < 0 {
		return codexProcess{}, false, fmt.Errorf("invalid process stat for PID %d", pid)
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) <= 19 {
		return codexProcess{}, false, fmt.Errorf("invalid process stat for PID %d", pid)
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return codexProcess{}, false, nil
	}
	return codexProcess{pid: pid, start: fields[19]}, true, nil
}

func closeCodex() error {
	const timeout = 5 * time.Second
	deadline := time.Now().Add(timeout)
	uid := strconv.Itoa(os.Getuid())
	signaled := make(map[codexProcess]bool)
	for {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return err
		}
		var remaining []string
		for _, entry := range entries {
			pid, err := strconv.Atoi(entry.Name())
			if err != nil || pid <= 0 || pid == os.Getpid() {
				continue
			}
			process, ok, err := readCodexProcess(pid, uid)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			remaining = append(remaining, entry.Name())
			if signaled[process] || !time.Now().Before(deadline) {
				continue
			}
			if err := terminateCodex(process, uid); err != nil {
				return fmt.Errorf("send SIGTERM to Codex PID %d: %w", pid, err)
			}
			signaled[process] = true
		}
		if len(remaining) == 0 {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("Codex did not exit within %s; remaining PIDs: %s", timeout, strings.Join(remaining, ", "))
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func terminateCodex(expected codexProcess, uid string) error {
	process, err := os.FindProcess(expected.pid)
	if err != nil {
		return err
	}
	defer process.Release()
	// Revalidate ownership and start time after obtaining the process handle.
	current, ok, err := readCodexProcess(expected.pid, uid)
	if err != nil || !ok || current != expected {
		return err
	}
	err = process.Signal(syscall.SIGTERM)
	if errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
