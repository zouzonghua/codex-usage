package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type antigravityStatus struct {
	Provider string         `json:"provider"`
	Account  string         `json:"account"`
	Windows  []geminiWindow `json:"windows"`
}

func findAgyExecutable() (string, error) {
	if override := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CLI_PATH")); override != "" {
		if info, err := os.Stat(override); err == nil && !info.IsDir() {
			return override, nil
		}
	}
	if path, err := exec.LookPath("agy"); err == nil {
		return path, nil
	}
	home, _ := os.UserHomeDir()
	candidates := []string{
		filepath.Join(home, ".gemini", "antigravity-cli", "bin", "agy"),
		filepath.Join(home, ".local", "bin", "agy"),
		"/opt/homebrew/bin/agy",
		"/usr/local/bin/agy",
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("could not find agy CLI; install Antigravity CLI first")
}

func parseAntigravityUsage(data []byte) (antigravityStatus, error) {
	var payload struct {
		Status  string `json:"status"`
		Command struct {
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						ID                string   `json:"id"`
						Name              string   `json:"name"`
						Window            string   `json:"window"`
						RemainingFraction *float64 `json:"remaining_fraction"`
						ResetTime         string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return antigravityStatus{}, errors.New("invalid agy usage output")
	}
	if payload.Status != "" && !strings.EqualFold(payload.Status, "SUCCESS") {
		return antigravityStatus{}, errors.New("Antigravity not logged in; run agy login first")
	}

	type rawBucket struct {
		window    string
		groupName string
		fraction  float64
		resetAt   string
	}
	var raw []rawBucket
	groupNames := map[string]struct{}{}
	for _, group := range payload.Command.Data.Groups {
		gName := strings.TrimSpace(group.Name)
		for _, bucket := range group.Buckets {
			if bucket.RemainingFraction == nil {
				continue
			}
			if gName != "" {
				groupNames[gName] = struct{}{}
			}
			w := first(bucket.Window, bucket.Name, bucket.ID, "Quota")
			fraction := *bucket.RemainingFraction
			if fraction < 0 {
				fraction = 0
			} else if fraction > 1 {
				fraction = 1
			}
			raw = append(raw, rawBucket{
				window:    w,
				groupName: gName,
				fraction:  fraction,
				resetAt:   bucket.ResetTime,
			})
		}
	}

	windowOrder := func(w string) int {
		switch strings.ToLower(w) {
		case "5h", "5-hour":
			return 0
		case "weekly":
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(raw, func(i, j int) bool {
		return windowOrder(raw[i].window) < windowOrder(raw[j].window)
	})

	multiGroup := len(groupNames) > 1
	status := antigravityStatus{
		Provider: "antigravity",
		Account:  "Antigravity (agy)",
		Windows:  make([]geminiWindow, 0, len(raw)),
	}
	for _, b := range raw {
		label := b.window
		switch strings.ToLower(b.window) {
		case "5h":
			label = "5-hour"
		case "weekly":
			label = "Weekly"
		}
		if multiGroup && b.groupName != "" {
			label = fmt.Sprintf("%s (%s)", b.groupName, label)
		}
		status.Windows = append(status.Windows, geminiWindow{
			Label:     label,
			Remaining: int(b.fraction*100 + 0.5),
			ResetAt:   b.resetAt,
		})
	}
	return status, nil
}

func fetchAntigravityStatus() (antigravityStatus, error) {
	exe, err := findAgyExecutable()
	if err != nil {
		return antigravityStatus{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "usage", "--json")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(strings.ToLower(msg), "login") || strings.Contains(strings.ToLower(msg), "auth") {
			return antigravityStatus{}, errors.New("Antigravity not logged in; run agy login first")
		}
		if msg != "" {
			return antigravityStatus{}, fmt.Errorf("agy usage failed: %s", msg)
		}
		return antigravityStatus{}, fmt.Errorf("agy usage failed: %w", err)
	}
	return parseAntigravityUsage(stdout.Bytes())
}

func runAntigravityCommand(args []string) error {
	switch args[0] {
	case "accounts":
		fmt.Println("* system\tAntigravity (agy)")
		return nil
	case "login":
		exe, err := findAgyExecutable()
		if err != nil {
			return err
		}
		cmd := exec.Command(exe, "login")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Run()
	case "status":
		if len(args) == 2 && args[1] == "--json" {
			status, err := fetchAntigravityStatus()
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(status)
		}
		return printAntigravityStatus(os.Stdout)
	default:
		return errors.New("unsupported command for provider antigravity; supported: status, accounts, login")
	}
}

func printAntigravityStatus(output io.Writer) error {
	status, err := fetchAntigravityStatus()
	if err != nil {
		return err
	}
	fmt.Fprintf(output, "* %s (system)\n", status.Account)
	for _, w := range status.Windows {
		fmt.Fprintf(output, "  %s: %s %d%% remaining (%s)\n", w.Label, quotaProgressBar(w.Remaining), w.Remaining, formatResetIn(w.ResetAt, time.Now()))
	}
	return nil
}
