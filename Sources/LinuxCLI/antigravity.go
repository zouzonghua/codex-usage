package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	agyTokenFileName       = "antigravity-oauth-token-unified"
	agyLegacyTokenFileName = "antigravity-oauth-token"
)

var agyTokenFileNames = []string{agyTokenFileName, agyLegacyTokenFileName}

type antigravityWindow struct {
	Label     string `json:"label"`
	Remaining int    `json:"remainingPercent"`
	ResetAt   string `json:"resetAt,omitempty"`
}

type antigravityStatus struct {
	Provider string              `json:"provider"`
	Account  string              `json:"account"`
	Windows  []antigravityWindow `json:"windows"`
}

type antigravityLogin struct {
	tokenData []byte
	email     string
	digest    string
}

type savedAntigravityLogin struct {
	id string
	antigravityLogin
}

type antigravityStore struct {
	root       string
	activeHome string
}

func newAntigravityStore(codexStore store) antigravityStore {
	home := strings.TrimSpace(os.Getenv("ANTIGRAVITY_HOME"))
	if home == "" {
		userHome, _ := os.UserHomeDir()
		home = filepath.Join(userHome, ".gemini", "antigravity-cli")
	}
	return antigravityStore{
		root:       codexStore.root,
		activeHome: home,
	}
}

func resolveAgyTokenFileName(dir string) string {
	for _, name := range agyTokenFileNames {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return name
		}
	}
	return agyTokenFileName
}

func (a antigravityStore) activeTokenFileName() string {
	return resolveAgyTokenFileName(a.activeHome)
}

func (a antigravityStore) activeTokenPath() string {
	return filepath.Join(a.activeHome, a.activeTokenFileName())
}

func (a antigravityStore) profileDir(id string) string {
	return filepath.Join(a.root, "antigravity-accounts", id)
}

func (a antigravityStore) profileTokenPath(id string) string {
	return filepath.Join(a.profileDir(id), agyTokenFileName)
}

func parseAntigravityLogin(tokenData []byte) (antigravityLogin, error) {
	if len(bytes.TrimSpace(tokenData)) == 0 {
		return antigravityLogin{}, errors.New("no Antigravity login found; run agy login first")
	}
	sum := sha256.Sum256(tokenData)
	digest := hex.EncodeToString(sum[:8])

	email := ""
	var obj map[string]any
	if json.Unmarshal(tokenData, &obj) == nil {
		email = first(claim(obj, "id_token_email"), claim(obj, "email"), claim(obj, "account_email"))
		if email == "" {
			if idToken := first(claim(obj, "id_token"), claim(obj, "idToken")); idToken != "" {
				if claims := tokenClaims(idToken); claims != nil {
					email = claim(claims, "email")
				}
			}
		}
	}

	return antigravityLogin{
		tokenData: tokenData,
		email:     email,
		digest:    digest,
	}, nil
}

func (l antigravityLogin) label(fallback string) string {
	if l.email != "" {
		return l.email
	}
	if fallback != "" && fallback != "system" && fallback != "current" {
		if len(fallback) > 8 {
			return "Antigravity (" + fallback[:8] + ")"
		}
		return "Antigravity (" + fallback + ")"
	}
	return "Antigravity (" + l.digest[:8] + ")"
}

func (l antigravityLogin) matches(other antigravityLogin) bool {
	if l.email != "" && other.email != "" {
		return strings.EqualFold(l.email, other.email)
	}
	return l.digest != "" && l.digest == other.digest
}

func (a antigravityStore) saved() ([]savedAntigravityLogin, error) {
	entries, err := os.ReadDir(filepath.Join(a.root, "antigravity-accounts"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var accounts []savedAntigravityLogin
	for _, entry := range entries {
		if !entry.IsDir() || !profileID.MatchString(entry.Name()) {
			continue
		}
		data, err := readAuth(a.profileTokenPath(entry.Name()))
		if err != nil || data == nil {
			continue
		}
		if login, err := parseAntigravityLogin(data); err == nil {
			accounts = append(accounts, savedAntigravityLogin{entry.Name(), login})
		}
	}
	return accounts, nil
}

func (a antigravityStore) listedAccounts() ([]savedAntigravityLogin, error) {
	data, err := readAuth(a.activeTokenPath())
	if err != nil {
		return nil, err
	}
	var accounts []savedAntigravityLogin
	var current antigravityLogin
	if data != nil {
		current, err = parseAntigravityLogin(data)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, savedAntigravityLogin{"system", current})
	}
	saved, err := a.saved()
	if err != nil {
		return nil, err
	}
	for _, account := range saved {
		if !current.matches(account.antigravityLogin) {
			accounts = append(accounts, account)
		}
	}
	return accounts, nil
}

func (a antigravityStore) archive(login antigravityLogin) (string, error) {
	saved, err := a.saved()
	if err != nil {
		return "", err
	}
	id := ""
	var expected []byte
	for _, existing := range saved {
		if login.matches(existing.antigravityLogin) {
			id = existing.id
			expected = existing.tokenData
			break
		}
	}
	if id == "" {
		id, err = newProfileID()
		if err != nil {
			return "", err
		}
	}
	if err := writeAuth(a.profileTokenPath(id), login.tokenData, expected); err != nil {
		return "", err
	}
	return id, nil
}

func (a antigravityStore) switchTargetAvailable(id string) error {
	if id == "system" {
		data, err := readAuth(a.activeTokenPath())
		if err != nil {
			return err
		}
		_, err = parseAntigravityLogin(data)
		return err
	}
	if !profileID.MatchString(id) {
		return errors.New("unknown Antigravity account ID; run accounts -p antigravity to list IDs")
	}
	data, err := readAuth(a.profileTokenPath(id))
	if err != nil {
		return err
	}
	_, err = parseAntigravityLogin(data)
	return err
}

func (a antigravityStore) activate(id string) (antigravityLogin, error) {
	if id == "system" {
		data, err := readAuth(a.activeTokenPath())
		if err != nil {
			return antigravityLogin{}, err
		}
		return parseAntigravityLogin(data)
	}
	if !profileID.MatchString(id) {
		return antigravityLogin{}, errors.New("unknown Antigravity account ID; run accounts -p antigravity to list IDs")
	}
	targetData, err := readAuth(a.profileTokenPath(id))
	if err != nil {
		return antigravityLogin{}, err
	}
	target, err := parseAntigravityLogin(targetData)
	if err != nil {
		return antigravityLogin{}, err
	}

	currentData, err := readAuth(a.activeTokenPath())
	if err != nil {
		return antigravityLogin{}, err
	}
	if currentData != nil {
		if current, err := parseAntigravityLogin(currentData); err == nil {
			if _, err := a.archive(current); err != nil {
				return antigravityLogin{}, err
			}
		}
	}
	if err := writeAuth(a.activeTokenPath(), targetData, currentData); err != nil {
		return antigravityLogin{}, err
	}
	return target, nil
}

func (a antigravityStore) removeSaved(id string) error {
	if id == "system" {
		return errors.New("cannot remove the active Antigravity account; switch away first")
	}
	if !profileID.MatchString(id) {
		return errors.New("unknown Antigravity account ID")
	}
	data, err := readAuth(a.profileTokenPath(id))
	if err != nil || data == nil {
		return errors.New("unknown Antigravity account ID")
	}
	target, err := parseAntigravityLogin(data)
	if err != nil {
		return err
	}
	if currentData, err := readAuth(a.activeTokenPath()); err == nil && currentData != nil {
		if current, err := parseAntigravityLogin(currentData); err == nil && current.matches(target) {
			return errors.New("cannot remove the active Antigravity account; switch away first")
		}
	}
	return os.RemoveAll(a.profileDir(id))
}

func (a antigravityStore) loginWithArgs(args []string) error {
	exe, err := findAgyExecutable()
	if err != nil {
		return err
	}
	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	directory, err := os.MkdirTemp(a.root, ".agy-login-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)

	ctx, cancel := context.WithTimeout(signals, 5*time.Minute)
	defer cancel()
	cmdArgs := []string{"login"}
	for _, arg := range args {
		if arg == "--no-browser" || arg == "--browser" {
			if arg == "--no-browser" {
				cmdArgs = append(cmdArgs, "--no-browser")
			}
		}
	}
	command := exec.CommandContext(ctx, exe, cmdArgs...)
	command.Dir = directory
	command.Env = isolatedAgyEnv(directory)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := command.Run(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("agy login failed: %w", err)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("login interrupted: %w", ctx.Err())
	}
	loginDir := filepath.Join(directory, ".gemini", "antigravity-cli")
	tokenData, err := readAuth(filepath.Join(loginDir, resolveAgyTokenFileName(loginDir)))
	if err != nil || tokenData == nil {
		return errors.New("agy did not write an Antigravity OAuth token file")
	}
	login, err := parseAntigravityLogin(tokenData)
	if err != nil {
		return err
	}
	id, err := a.archive(login)
	if err != nil {
		return err
	}
	fmt.Printf("Saved %s (%s)\n", login.label(id), id)
	return nil
}

func isolatedAgyEnv(homeDir string) []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if key == "HOME" || key == "ANTIGRAVITY_HOME" {
			continue
		}
		env = append(env, entry)
	}
	return append(env, "HOME="+homeDir)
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
		window     string
		groupName  string
		groupIndex int
		fraction   float64
		resetAt    string
	}
	var raw []rawBucket
	groupNames := map[string]struct{}{}
	for groupIndex, group := range payload.Command.Data.Groups {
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
				window:     w,
				groupName:  gName,
				groupIndex: groupIndex,
				fraction:   fraction,
				resetAt:    bucket.ResetTime,
			})
		}
	}

	groupOrder := func(name string) int {
		lower := strings.ToLower(name)
		switch {
		case strings.Contains(lower, "gemini"):
			return 0
		case strings.Contains(lower, "claude") || strings.Contains(lower, "gpt"):
			return 1
		default:
			return 2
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
		gi, gj := groupOrder(raw[i].groupName), groupOrder(raw[j].groupName)
		if gi != gj {
			return gi < gj
		}
		if raw[i].groupIndex != raw[j].groupIndex {
			return raw[i].groupIndex < raw[j].groupIndex
		}
		return windowOrder(raw[i].window) < windowOrder(raw[j].window)
	})

	multiGroup := len(groupNames) > 1
	status := antigravityStatus{
		Provider: "antigravity",
		Account:  "Antigravity (agy)",
		Windows:  make([]antigravityWindow, 0, len(raw)),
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
		status.Windows = append(status.Windows, antigravityWindow{
			Label:     label,
			Remaining: int(b.fraction*100 + 0.5),
			ResetAt:   b.resetAt,
		})
	}
	return status, nil
}

func fetchAntigravityStatus(customHome string) (antigravityStatus, []byte, error) {
	exe, err := findAgyExecutable()
	if err != nil {
		return antigravityStatus{}, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "usage", "--json")
	if customHome != "" {
		cmd.Env = isolatedAgyEnv(customHome)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(strings.ToLower(msg), "login") || strings.Contains(strings.ToLower(msg), "auth") {
			return antigravityStatus{}, nil, errors.New("Antigravity not logged in; run agy login first")
		}
		if msg != "" {
			return antigravityStatus{}, nil, fmt.Errorf("agy usage failed: %s", msg)
		}
		return antigravityStatus{}, nil, fmt.Errorf("agy usage failed: %w", err)
	}
	status, err := parseAntigravityUsage(stdout.Bytes())
	if err != nil {
		return antigravityStatus{}, nil, err
	}
	var updatedToken []byte
	if customHome != "" {
		agyDir := filepath.Join(customHome, ".gemini", "antigravity-cli")
		updatedToken, _ = readAuth(filepath.Join(agyDir, resolveAgyTokenFileName(agyDir)))
	}
	return status, updatedToken, nil
}

func fetchAntigravityStatusForAccount(a antigravityStore, account savedAntigravityLogin) (antigravityStatus, error) {
	if account.id == "system" {
		status, _, err := fetchAntigravityStatus("")
		if err != nil {
			return antigravityStatus{}, err
		}
		status.Account = account.label("system")
		return status, nil
	}

	tempHome, err := os.MkdirTemp(a.root, ".agy-query-")
	if err != nil {
		return antigravityStatus{}, err
	}
	defer os.RemoveAll(tempHome)

	agyDir := filepath.Join(tempHome, ".gemini", "antigravity-cli")
	stagedTokenPath := filepath.Join(agyDir, a.activeTokenFileName())
	if err := writeAuth(stagedTokenPath, account.tokenData, nil); err != nil {
		return antigravityStatus{}, err
	}
	// agy requires settings.json / session marker alongside the token file to recognize login state.
	for _, extra := range []string{"antigravity-oauth-token-unified-session", "settings.json"} {
		if extraData, readErr := readAuth(filepath.Join(a.activeHome, extra)); readErr == nil && extraData != nil {
			_ = writeAuth(filepath.Join(agyDir, extra), extraData, nil)
		}
	}

	status, updatedToken, err := fetchAntigravityStatus(tempHome)
	if err != nil {
		return antigravityStatus{}, err
	}
	if len(updatedToken) > 0 && !bytes.Equal(updatedToken, account.tokenData) {
		_ = writeAuth(a.profileTokenPath(account.id), updatedToken, account.tokenData)
	}
	status.Account = account.label(account.id)
	return status, nil
}

func printAntigravityStatuses(output io.Writer, a antigravityStore) error {
	accounts, err := a.listedAccounts()
	if err != nil {
		return err
	}
	if len(accounts) == 0 {
		_, err := parseAntigravityLogin(nil)
		return err
	}
	failed := 0
	for index, account := range accounts {
		if index > 0 {
			fmt.Fprintln(output)
		}
		fmt.Fprintf(output, "%s %s (%s)\n", accountMarker(account.id), account.label(account.id), account.id)
		status, err := fetchAntigravityStatusForAccount(a, account)
		if err != nil {
			fmt.Fprintf(output, "  Quota unavailable: %v\n", err)
			failed++
			continue
		}
		now := time.Now()
		for _, w := range status.Windows {
			printQuotaLine(output, "  "+w.Label, w.Remaining, w.ResetAt, now)
		}
	}
	if failed != 0 {
		return fmt.Errorf("quota unavailable for %d of %d Antigravity accounts", failed, len(accounts))
	}
	return nil
}

func printAntigravityAccounts(output io.Writer, a antigravityStore) error {
	accounts, err := a.listedAccounts()
	if err != nil {
		return err
	}
	for _, account := range accounts {
		label := account.id
		if account.id == "system" {
			label = "current"
		}
		fmt.Fprintf(output, "%s %s\t%s\n", accountMarker(account.id), account.id, account.label(label))
	}
	return nil
}

func runAntigravityCommand(codexStore store, args []string) error {
	a := newAntigravityStore(codexStore)
	switch args[0] {
	case "accounts":
		return printAntigravityAccounts(os.Stdout, a)
	case "import":
		tokenPath := a.activeTokenPath()
		if len(args) == 2 {
			found := false
			for _, dir := range []string{args[1], filepath.Join(args[1], ".gemini", "antigravity-cli")} {
				for _, name := range agyTokenFileNames {
					candidate := filepath.Join(dir, name)
					if _, err := os.Stat(candidate); err == nil {
						tokenPath = candidate
						found = true
						break
					}
				}
				if found {
					break
				}
			}
			if !found {
				tokenPath = filepath.Join(args[1], ".gemini", "antigravity-cli", agyTokenFileName)
			}
		}
		data, err := readAuth(tokenPath)
		if err != nil {
			return err
		}
		login, err := parseAntigravityLogin(data)
		if err != nil {
			return err
		}
		id, err := a.archive(login)
		if err != nil {
			return err
		}
		fmt.Printf("Saved %s\n", login.label(id))
		return nil
	case "switch":
		if err := a.switchTargetAvailable(args[1]); err != nil {
			return err
		}
		login, err := a.activate(args[1])
		if err != nil {
			return err
		}
		if err := closeAgy(); err != nil {
			return err
		}
		fmt.Printf("Active Antigravity login: %s. Start a new agy session.\n", login.label(args[1]))
		return nil
	case "remove":
		return a.removeSaved(args[1])
	case "login":
		return a.loginWithArgs(args[1:])
	case "status":
		if len(args) == 2 && args[1] == "--json" {
			data, err := readAuth(a.activeTokenPath())
			if err != nil {
				return err
			}
			login, err := parseAntigravityLogin(data)
			if err != nil {
				return err
			}
			status, _, err := fetchAntigravityStatus("")
			if err != nil {
				return err
			}
			status.Account = login.label("system")
			return json.NewEncoder(os.Stdout).Encode(status)
		}
		return printAntigravityStatuses(os.Stdout, a)
	default:
		return errors.New("unsupported command for provider antigravity")
	}
}
