package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func isolatedCodexEnv(directory string) []string {
	var environment []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "CODEX_HOME", "CODEX_ACCESS_TOKEN", "CODEX_API_KEY", "OPENAI_API_KEY",
			"OPENAI_IDENTITY_TOKEN_FILE", "OPENAI_FEDERATION_RULE_ID":
			continue
		}
		environment = append(environment, entry)
	}
	return append(environment, "CODEX_HOME="+directory)
}

func (s store) savedByID(id string) (login, error) {
	accounts, err := s.saved()
	if err != nil {
		return login{}, err
	}
	for _, account := range accounts {
		if account.id == id {
			return account.login, nil
		}
	}
	return login{}, errors.New("unknown account ID; run accounts to list IDs")
}

func (s store) loginWithArgs(args []string) error {
	var id string
	browser := false
	for _, arg := range args {
		switch {
		case arg == "--browser" && !browser:
			browser = true
		case arg != "" && !strings.HasPrefix(arg, "-") && id == "":
			id = arg
		default:
			return errors.New("invalid login arguments; run login --help")
		}
	}
	return s.authorizeLogin(id, browser)
}

func (s store) authorizeLogin(id string, browser bool) (result error) {
	var target login
	path := s.active
	if id != "" {
		var err error
		if id == "system" {
			var data []byte
			data, err = readAuth(path)
			if err == nil {
				target, err = parseLogin(data)
			}
		} else {
			target, err = s.savedByID(id)
			path = s.profilePath(id)
		}
		if err != nil {
			return err
		}
	}

	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	directory, err := os.MkdirTemp(s.root, ".device-login-")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.RemoveAll(directory); err != nil {
			result = errors.Join(result, fmt.Errorf("clean up temporary login credentials: %w", err))
		}
	}()
	ctx, cancel := context.WithTimeout(signals, 5*time.Minute)
	defer cancel()
	args := []string{"-c", `cli_auth_credentials_store="file"`, "login"}
	if browser {
		printBrowserLoginHint()
	} else {
		args = append(args, "--device-auth")
	}
	command := exec.CommandContext(ctx, "codex", args...)
	command.Dir = directory
	command.Env = isolatedCodexEnv(directory)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = command.Run()
	if ctx.Err() != nil {
		return fmt.Errorf("login interrupted: %w", ctx.Err())
	}
	if err != nil {
		return fmt.Errorf("codex login failed: %w", err)
	}
	data, err := readAuth(filepath.Join(directory, "auth.json"))
	if err != nil {
		return err
	}
	account, err := parseLogin(data)
	if err != nil {
		return err
	}
	if !account.expiry.IsZero() && !account.expiry.After(time.Now()) {
		return errors.New("login returned expired credentials")
	}
	if id == "" {
		id, err = s.archive(account)
		if err != nil {
			return err
		}
		fmt.Printf("Saved %s (%s)\n", account.label(id), id)
		return nil
	}
	if !target.matches(account) {
		return errors.New("login returned a different account or workspace")
	}
	if account.olderThan(target) {
		return errors.New("login returned stale credentials")
	}
	if err := writeAuth(path, account.data, target.data); err != nil {
		return err
	}
	fmt.Printf("Reauthorized %s (%s)\n", account.label(id), id)
	return nil
}

func printBrowserLoginHint() {
	destination := "user@debian-host"
	account, accountErr := user.Current()
	hostname, hostErr := os.Hostname()
	if accountErr == nil && hostErr == nil && account.Username != "" && hostname != "" {
		destination = account.Username + "@" + hostname
	}
	quoted := "'" + strings.ReplaceAll(destination, "'", "'\\''") + "'"
	fmt.Fprintf(os.Stderr, "If you are on SSH, open a new terminal on the computer with your browser and run:\n"+
		"  ssh -N -o ExitOnForwardFailure=yes -L localhost:1455:localhost:1455 -- %s\n"+
		"Use your usual SSH hostname or alias if needed. Keep the tunnel open and open the login URL in your browser.\n", quoted)
}

func (s store) removeSaved(id string) error {
	account, err := s.savedByID(id)
	if err != nil {
		return err
	}
	data, err := readAuth(s.active)
	if err != nil {
		return err
	}
	if data != nil {
		active, err := parseLogin(data)
		if err != nil {
			return err
		}
		if active.matches(account) {
			return errors.New("switch away from this account before removing it")
		}
	}
	if err := os.Remove(s.profilePath(id)); err != nil {
		return err
	}
	// Remove only an empty profile directory; preserve other files.
	_ = os.Remove(filepath.Dir(s.profilePath(id)))
	fmt.Printf("Removed %s (%s)\n", account.label(id), id)
	return nil
}
