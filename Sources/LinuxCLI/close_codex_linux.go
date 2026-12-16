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

type trackedProcess struct {
	pid   int
	start string
}

func readTrackedProcess(pid int, uid string, procName string) (trackedProcess, bool, error) {
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	status, err := os.ReadFile(filepath.Join(dir, "status"))
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return trackedProcess{}, false, nil
	}
	if err != nil {
		return trackedProcess{}, false, err
	}
	matched, own := false, false
	for _, line := range strings.Split(string(status), "\n") {
		key, value, _ := strings.Cut(line, ":")
		switch key {
		case "Name":
			matched = strings.TrimSpace(value) == procName
		case "Uid":
			ids := strings.Fields(value)
			own = len(ids) >= 2 && ids[0] == uid && ids[1] == uid
		}
	}
	if !matched || !own {
		return trackedProcess{}, false, nil
	}

	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if errors.Is(err, os.ErrNotExist) {
		return trackedProcess{}, false, nil
	}
	if err != nil {
		return trackedProcess{}, false, err
	}
	// The comm field may contain parentheses, so locate its final delimiter.
	end := strings.LastIndexByte(string(stat), ')')
	if end < 0 {
		return trackedProcess{}, false, fmt.Errorf("invalid process stat for PID %d", pid)
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) <= 19 {
		return trackedProcess{}, false, fmt.Errorf("invalid process stat for PID %d", pid)
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return trackedProcess{}, false, nil
	}
	return trackedProcess{pid: pid, start: fields[19]}, true, nil
}

func closeCodex() error {
	return closeProcessByName("codex", "Codex")
}

func closeAgy() error {
	return closeProcessByName("agy", "Antigravity")
}

func closeProcessByName(procName, displayName string) error {
	const (
		gracefulTimeout = 3 * time.Second
		forceTimeout    = 2 * time.Second
	)
	uid := strconv.Itoa(os.Getuid())
	remaining, err := signalAndWaitProcesses(procName, displayName, uid, syscall.SIGTERM, gracefulTimeout)
	if err != nil {
		return err
	}
	if len(remaining) == 0 {
		return nil
	}
	remaining, err = signalAndWaitProcesses(procName, displayName, uid, syscall.SIGKILL, forceTimeout)
	if err != nil {
		return err
	}
	if len(remaining) == 0 {
		return nil
	}
	return fmt.Errorf("%s did not exit after SIGTERM and SIGKILL; remaining PIDs: %s", displayName, strings.Join(remaining, ", "))
}

func signalAndWaitProcesses(procName, displayName, uid string, sig syscall.Signal, timeout time.Duration) ([]string, error) {
	deadline := time.Now().Add(timeout)
	signaled := make(map[trackedProcess]bool)
	for {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return nil, err
		}
		var remaining []string
		for _, entry := range entries {
			pid, err := strconv.Atoi(entry.Name())
			if err != nil || pid <= 0 || pid == os.Getpid() {
				continue
			}
			process, ok, err := readTrackedProcess(pid, uid, procName)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			remaining = append(remaining, entry.Name())
			if signaled[process] || !time.Now().Before(deadline) {
				continue
			}
			if err := signalTrackedProcess(process, uid, procName, sig); err != nil {
				return nil, fmt.Errorf("send %v to %s PID %d: %w", sig, displayName, pid, err)
			}
			signaled[process] = true
		}
		if len(remaining) == 0 || !time.Now().Before(deadline) {
			return remaining, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func signalTrackedProcess(expected trackedProcess, uid, procName string, sig syscall.Signal) error {
	process, err := os.FindProcess(expected.pid)
	if err != nil {
		return err
	}
	defer process.Release()
	// Revalidate ownership and start time after obtaining the process handle.
	current, ok, err := readTrackedProcess(expected.pid, uid, procName)
	if err != nil || !ok || current != expected {
		return err
	}
	err = process.Signal(sig)
	if errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
