package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	geminiDefaultBaseURL = "https://cloudcode-pa.googleapis.com"
	geminiTokenEndpoint  = "https://oauth2.googleapis.com/token"
)

var (
	geminiClientIDPattern     = regexp.MustCompile(`OAUTH_CLIENT_ID\s*=\s*['"]([^'"]+)['"]`)
	geminiClientSecretPattern = regexp.MustCompile(`OAUTH_CLIENT_SECRET\s*=\s*['"]([^'"]+)['"]`)
)

type geminiLogin struct {
	credsData    []byte
	accountsData []byte
	accessToken  string
	refreshToken string
	email        string
	expiry       time.Time
}

type savedGeminiLogin struct {
	id string
	geminiLogin
}

type geminiStore struct {
	root       string
	activeHome string
}

type geminiWindow struct {
	Label     string `json:"label"`
	Remaining int    `json:"remainingPercent"`
	ResetAt   string `json:"resetAt,omitempty"`
}

type geminiStatus struct {
	Provider string         `json:"provider"`
	Account  string         `json:"account"`
	Plan     string         `json:"plan,omitempty"`
	Windows  []geminiWindow `json:"windows"`
}

type geminiOAuthConfig struct {
	clientID     string
	clientSecret string
}

func newGeminiStore(codexStore store) geminiStore {
	home := first(os.Getenv("GEMINI_HOME"), os.Getenv("GEMINI_CLI_HOME"))
	if home == "" {
		userHome, _ := os.UserHomeDir()
		home = filepath.Join(userHome, ".gemini")
	}
	return geminiStore{
		root:       codexStore.root,
		activeHome: home,
	}
}

func (g geminiStore) activeCredsPath() string {
	return filepath.Join(g.activeHome, "oauth_creds.json")
}

func (g geminiStore) activeAccountsPath() string {
	return filepath.Join(g.activeHome, "google_accounts.json")
}

func (g geminiStore) profileDir(id string) string {
	return filepath.Join(g.root, "gemini-accounts", id)
}

func (g geminiStore) profileCredsPath(id string) string {
	return filepath.Join(g.profileDir(id), "oauth_creds.json")
}

func (g geminiStore) profileAccountsPath(id string) string {
	return filepath.Join(g.profileDir(id), "google_accounts.json")
}

func parseGeminiLogin(credsData, accountsData []byte) (geminiLogin, error) {
	if credsData == nil {
		return geminiLogin{}, errors.New("no Gemini login found; run gemini first")
	}
	var creds struct {
		AccessToken  string  `json:"access_token"`
		RefreshToken string  `json:"refresh_token"`
		IDToken      string  `json:"id_token"`
		ExpiryDate   float64 `json:"expiry_date"`
	}
	if json.Unmarshal(credsData, &creds) != nil || strings.TrimSpace(creds.AccessToken) == "" {
		return geminiLogin{}, errors.New("invalid Gemini oauth_creds.json")
	}
	email := ""
	if accountsData != nil {
		var accounts struct {
			Active string `json:"active"`
		}
		if json.Unmarshal(accountsData, &accounts) == nil {
			email = strings.TrimSpace(accounts.Active)
		}
	}
	if email == "" && creds.IDToken != "" {
		if claims := tokenClaims(creds.IDToken); claims != nil {
			email = claim(claims, "email")
		}
	}
	var expiry time.Time
	if creds.ExpiryDate > 0 {
		seconds := creds.ExpiryDate
		if seconds > 10_000_000_000 {
			seconds = seconds / 1000.0
		}
		expiry = time.Unix(int64(seconds), 0)
	}
	return geminiLogin{
		credsData:    credsData,
		accountsData: accountsData,
		accessToken:  strings.TrimSpace(creds.AccessToken),
		refreshToken: strings.TrimSpace(creds.RefreshToken),
		email:        email,
		expiry:       expiry,
	}, nil
}

func (g geminiLogin) label(fallback string) string {
	if g.email != "" {
		return g.email
	}
	return fallback
}

func (g geminiLogin) matches(other geminiLogin) bool {
	if g.email == "" || other.email == "" {
		return false
	}
	return strings.EqualFold(g.email, other.email)
}

func (g geminiStore) saved() ([]savedGeminiLogin, error) {
	entries, err := os.ReadDir(filepath.Join(g.root, "gemini-accounts"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var accounts []savedGeminiLogin
	for _, entry := range entries {
		if !entry.IsDir() || !profileID.MatchString(entry.Name()) {
			continue
		}
		credsData, err := readAuth(g.profileCredsPath(entry.Name()))
		if err != nil || credsData == nil {
			continue
		}
		accountsData, _ := readAuth(g.profileAccountsPath(entry.Name()))
		if account, err := parseGeminiLogin(credsData, accountsData); err == nil {
			accounts = append(accounts, savedGeminiLogin{entry.Name(), account})
		}
	}
	return accounts, nil
}

func (g geminiStore) listedAccounts() ([]savedGeminiLogin, error) {
	credsData, err := readAuth(g.activeCredsPath())
	if err != nil {
		return nil, err
	}
	accountsData, _ := readAuth(g.activeAccountsPath())
	var accounts []savedGeminiLogin
	var current geminiLogin
	if credsData != nil {
		current, err = parseGeminiLogin(credsData, accountsData)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, savedGeminiLogin{"system", current})
	}
	saved, err := g.saved()
	if err != nil {
		return nil, err
	}
	for _, account := range saved {
		if !current.matches(account.geminiLogin) {
			accounts = append(accounts, account)
		}
	}
	return accounts, nil
}

func (g geminiStore) archive(account geminiLogin) (string, error) {
	saved, err := g.saved()
	if err != nil {
		return "", err
	}
	id := ""
	var expectedCreds, expectedAccounts []byte
	for _, existing := range saved {
		if account.matches(existing.geminiLogin) {
			id = existing.id
			expectedCreds = existing.credsData
			expectedAccounts = existing.accountsData
			break
		}
	}
	if id == "" {
		id, err = newProfileID()
		if err != nil {
			return "", err
		}
	}
	if err := writeAuth(g.profileCredsPath(id), account.credsData, expectedCreds); err != nil {
		return "", err
	}
	accountsData := account.accountsData
	if accountsData == nil && account.email != "" {
		accountsData, _ = json.MarshalIndent(map[string]any{"active": account.email, "old": []string{}}, "", "  ")
	}
	if accountsData != nil {
		if err := writeAuth(g.profileAccountsPath(id), accountsData, expectedAccounts); err != nil {
			return "", err
		}
	}
	return id, nil
}

func (g geminiStore) activate(id string) (geminiLogin, error) {
	if id == "system" {
		credsData, err := readAuth(g.activeCredsPath())
		if err != nil {
			return geminiLogin{}, err
		}
		accountsData, _ := readAuth(g.activeAccountsPath())
		return parseGeminiLogin(credsData, accountsData)
	}
	if !profileID.MatchString(id) {
		return geminiLogin{}, errors.New("unknown Gemini account ID; run accounts --provider gemini to list IDs")
	}
	targetCreds, err := readAuth(g.profileCredsPath(id))
	if err != nil {
		return geminiLogin{}, err
	}
	targetAccounts, _ := readAuth(g.profileAccountsPath(id))
	target, err := parseGeminiLogin(targetCreds, targetAccounts)
	if err != nil {
		return geminiLogin{}, err
	}

	currentCreds, err := readAuth(g.activeCredsPath())
	if err != nil {
		return geminiLogin{}, err
	}
	if currentCreds != nil {
		currentAccounts, _ := readAuth(g.activeAccountsPath())
		if current, err := parseGeminiLogin(currentCreds, currentAccounts); err == nil {
			if _, err := g.archive(current); err != nil {
				return geminiLogin{}, err
			}
		}
	}

	if err := writeAuth(g.activeCredsPath(), targetCreds, currentCreds); err != nil {
		return geminiLogin{}, err
	}
	currentAccounts, _ := readAuth(g.activeAccountsPath())
	if targetAccounts != nil {
		if err := writeAuth(g.activeAccountsPath(), targetAccounts, currentAccounts); err != nil {
			return geminiLogin{}, err
		}
	} else if target.email != "" {
		generated, _ := json.MarshalIndent(map[string]any{"active": target.email, "old": []string{}}, "", "  ")
		if err := writeAuth(g.activeAccountsPath(), generated, currentAccounts); err != nil {
			return geminiLogin{}, err
		}
	}
	return target, nil
}

func (g geminiStore) removeSaved(id string) error {
	if id == "system" {
		return errors.New("cannot remove the active Gemini account; switch away first")
	}
	if !profileID.MatchString(id) {
		return errors.New("unknown Gemini account ID")
	}
	credsData, err := readAuth(g.profileCredsPath(id))
	if err != nil || credsData == nil {
		return errors.New("unknown Gemini account ID")
	}
	accountsData, _ := readAuth(g.profileAccountsPath(id))
	target, err := parseGeminiLogin(credsData, accountsData)
	if err != nil {
		return err
	}
	if currentCreds, err := readAuth(g.activeCredsPath()); err == nil && currentCreds != nil {
		currentAccounts, _ := readAuth(g.activeAccountsPath())
		if current, err := parseGeminiLogin(currentCreds, currentAccounts); err == nil && current.matches(target) {
			return errors.New("cannot remove the active Gemini account; switch away first")
		}
	}
	return os.RemoveAll(g.profileDir(id))
}

func (g geminiStore) loginWithArgs(args []string) error {
	if len(args) > 1 {
		return errors.New("invalid login arguments")
	}
	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	directory, err := os.MkdirTemp(g.root, ".gemini-login-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)

	ctx, cancel := context.WithTimeout(signals, 5*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "gemini")
	command.Dir = directory
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if key == "HOME" || key == "GEMINI_HOME" || key == "GEMINI_CLI_HOME" {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "HOME="+directory, "GEMINI_HOME="+filepath.Join(directory, ".gemini"))
	command.Env = env
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := command.Run(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("gemini login failed: %w", err)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("login interrupted: %w", ctx.Err())
	}
	credsData, err := readAuth(filepath.Join(directory, ".gemini", "oauth_creds.json"))
	if err != nil || credsData == nil {
		return errors.New("gemini did not write oauth_creds.json")
	}
	accountsData, _ := readAuth(filepath.Join(directory, ".gemini", "google_accounts.json"))
	account, err := parseGeminiLogin(credsData, accountsData)
	if err != nil {
		return err
	}
	id, err := g.archive(account)
	if err != nil {
		return err
	}
	fmt.Printf("Saved Gemini account %s (%s)\n", account.label(id), id)
	return nil
}

func discoverGeminiOAuthConfig() (geminiOAuthConfig, error) {
	executable, err := exec.LookPath("gemini")
	if err != nil {
		return geminiOAuthConfig{}, errors.New("could not find gemini CLI to refresh OAuth token")
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		resolved = executable
	}
	packageDir := filepath.Dir(filepath.Dir(resolved))
	var found geminiOAuthConfig
	_ = filepath.WalkDir(packageDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || entry.Name() != "oauth2.js" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		if cfg, ok := extractGeminiOAuthConfig(string(raw)); ok {
			found = cfg
			return filepath.SkipAll
		}
		return nil
	})
	if found.clientID == "" || found.clientSecret == "" {
		return geminiOAuthConfig{}, errors.New("could not extract OAuth client configuration from gemini CLI")
	}
	return found, nil
}

func extractGeminiOAuthConfig(source string) (geminiOAuthConfig, bool) {
	idMatch := geminiClientIDPattern.FindStringSubmatch(source)
	secretMatch := geminiClientSecretPattern.FindStringSubmatch(source)
	if len(idMatch) < 2 || len(secretMatch) < 2 {
		return geminiOAuthConfig{}, false
	}
	return geminiOAuthConfig{
		clientID:     strings.TrimSpace(idMatch[1]),
		clientSecret: strings.TrimSpace(secretMatch[1]),
	}, true
}

func refreshGeminiCredentials(
	client *http.Client,
	tokenEndpoint string,
	account geminiLogin,
	config geminiOAuthConfig,
) (geminiLogin, error) {
	if account.refreshToken == "" {
		return geminiLogin{}, errors.New("Gemini login expired; run gemini to reauthenticate")
	}
	form := url.Values{
		"client_id":     {config.clientID},
		"client_secret": {config.clientSecret},
		"refresh_token": {account.refreshToken},
		"grant_type":    {"refresh_token"},
	}
	request, err := http.NewRequest(http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return geminiLogin{}, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")

	response, err := client.Do(request)
	if err != nil {
		return geminiLogin{}, errors.New("could not reach Google OAuth service")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return geminiLogin{}, httpStatus(response.StatusCode)
	}
	var tokenResp struct {
		AccessToken string  `json:"access_token"`
		IDToken     string  `json:"id_token"`
		ExpiresIn   float64 `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&tokenResp); err != nil || tokenResp.AccessToken == "" {
		return geminiLogin{}, errors.New("invalid OAuth refresh response")
	}

	var raw map[string]any
	if err := json.Unmarshal(account.credsData, &raw); err != nil {
		return geminiLogin{}, err
	}
	raw["access_token"] = tokenResp.AccessToken
	if tokenResp.IDToken != "" {
		raw["id_token"] = tokenResp.IDToken
	}
	if tokenResp.ExpiresIn > 0 {
		raw["expiry_date"] = time.Now().Add(time.Duration(tokenResp.ExpiresIn) * time.Second).UnixMilli()
	}
	updatedBytes, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return geminiLogin{}, err
	}
	return parseGeminiLogin(updatedBytes, account.accountsData)
}

func requestGeminiJSON(client *http.Client, endpoint string, token string, body any, dest any) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	request, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "CodexUsage")
	response, err := client.Do(request)
	if err != nil {
		return errors.New("could not reach Gemini quota service")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return httpStatus(response.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(dest); err != nil {
		return errors.New("invalid Gemini quota response")
	}
	return nil
}

func fetchGeminiStatus(client *http.Client, baseURL string, account geminiLogin) (geminiStatus, error) {
	var loadResp struct {
		Project     string `json:"cloudaicompanionProject"`
		CurrentTier struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"currentTier"`
		PaidTier struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"paidTier"`
	}
	loadBody := map[string]any{
		"metadata": map[string]string{
			"ideType":    "GEMINI_CLI",
			"pluginType": "GEMINI",
		},
	}
	if err := requestGeminiJSON(client, baseURL+"/v1internal:loadCodeAssist", account.accessToken, loadBody, &loadResp); err != nil {
		return geminiStatus{}, err
	}
	plan := first(loadResp.PaidTier.Name, loadResp.PaidTier.ID, loadResp.CurrentTier.Name, loadResp.CurrentTier.ID)
	status := geminiStatus{
		Provider: "gemini",
		Account:  account.label("current"),
		Plan:     plan,
		Windows:  []geminiWindow{},
	}
	if strings.TrimSpace(loadResp.Project) == "" {
		return status, nil
	}

	var quotaResp struct {
		Buckets []struct {
			ModelID           string   `json:"modelId"`
			RemainingFraction *float64 `json:"remainingFraction"`
			ResetTime         string   `json:"resetTime"`
		} `json:"buckets"`
	}
	if err := requestGeminiJSON(client, baseURL+"/v1internal:retrieveUserQuota", account.accessToken, map[string]string{"project": loadResp.Project}, &quotaResp); err != nil {
		return geminiStatus{}, err
	}

	type groupBucket struct {
		minFraction float64
		resetAt     string
	}
	grouped := map[string]groupBucket{}
	for _, bucket := range quotaResp.Buckets {
		if strings.TrimSpace(bucket.ModelID) == "" || bucket.RemainingFraction == nil {
			continue
		}
		label := geminiBucketLabel(bucket.ModelID)
		fraction := *bucket.RemainingFraction
		if fraction < 0 {
			fraction = 0
		} else if fraction > 1 {
			fraction = 1
		}
		if existing, ok := grouped[label]; !ok {
			grouped[label] = groupBucket{minFraction: fraction, resetAt: bucket.ResetTime}
		} else {
			if fraction < existing.minFraction {
				existing.minFraction = fraction
				if bucket.ResetTime != "" {
					existing.resetAt = bucket.ResetTime
				}
			} else if existing.resetAt == "" {
				existing.resetAt = bucket.ResetTime
			}
			grouped[label] = existing
		}
	}

	priority := map[string]int{"Pro": 0, "Flash": 1, "Flash Lite": 2}
	labels := make([]string, 0, len(grouped))
	for label := range grouped {
		labels = append(labels, label)
	}
	sort.Slice(labels, func(i, j int) bool {
		pi, okI := priority[labels[i]]
		pj, okJ := priority[labels[j]]
		if okI && okJ && pi != pj {
			return pi < pj
		}
		if okI != okJ {
			return okI
		}
		return labels[i] < labels[j]
	})
	for _, label := range labels {
		b := grouped[label]
		status.Windows = append(status.Windows, geminiWindow{
			Label:     label,
			Remaining: int(b.minFraction*100 + 0.5),
			ResetAt:   b.resetAt,
		})
	}
	return status, nil
}

func geminiBucketLabel(modelID string) string {
	lower := strings.ToLower(modelID)
	switch {
	case strings.Contains(lower, "flash-lite"), strings.Contains(lower, "flash_lite"):
		return "Flash Lite"
	case strings.Contains(lower, "flash"):
		return "Flash"
	case strings.Contains(lower, "pro"):
		return "Pro"
	default:
		return modelID
	}
}

func quotaForGeminiLogin(
	g geminiStore,
	credsPath string,
	account geminiLogin,
	client *http.Client,
	baseURL string,
	tokenEndpoint string,
	configProvider func() (geminiOAuthConfig, error),
) (geminiStatus, error) {
	expired := !account.expiry.IsZero() && !account.expiry.After(time.Now().Add(time.Minute))
	if expired {
		cfg, err := configProvider()
		if err != nil {
			return geminiStatus{}, err
		}
		updated, err := refreshGeminiCredentials(client, tokenEndpoint, account, cfg)
		if err != nil {
			return geminiStatus{}, err
		}
		_ = writeAuth(credsPath, updated.credsData, account.credsData)
		account = updated
	}
	status, err := fetchGeminiStatus(client, baseURL, account)
	if err != httpStatus(http.StatusUnauthorized) || expired {
		return status, err
	}
	cfg, cfgErr := configProvider()
	if cfgErr != nil {
		return geminiStatus{}, cfgErr
	}
	updated, refreshErr := refreshGeminiCredentials(client, tokenEndpoint, account, cfg)
	if refreshErr != nil {
		return geminiStatus{}, refreshErr
	}
	_ = writeAuth(credsPath, updated.credsData, account.credsData)
	return fetchGeminiStatus(client, baseURL, updated)
}

func runGeminiCommand(codexStore store, args []string) error {
	g := newGeminiStore(codexStore)
	switch args[0] {
	case "accounts":
		accounts, err := g.listedAccounts()
		if err != nil {
			return err
		}
		for _, account := range accounts {
			label := account.id
			if account.id == "system" {
				label = "current"
			}
			fmt.Printf("%s %s\t%s\n", accountMarker(account.id), account.id, account.label(label))
		}
	case "import":
		credsPath := g.activeCredsPath()
		accountsPath := g.activeAccountsPath()
		if len(args) == 2 {
			credsPath = filepath.Join(args[1], "oauth_creds.json")
			accountsPath = filepath.Join(args[1], "google_accounts.json")
		}
		credsData, err := readAuth(credsPath)
		if err != nil {
			return err
		}
		accountsData, _ := readAuth(accountsPath)
		account, err := parseGeminiLogin(credsData, accountsData)
		if err != nil {
			return err
		}
		id, err := g.archive(account)
		if err != nil {
			return err
		}
		fmt.Printf("Saved %s\n", account.label(id))
	case "switch":
		account, err := g.activate(args[1])
		if err != nil {
			return err
		}
		fmt.Printf("Active Gemini login: %s.\n", account.label(args[1]))
	case "remove":
		return g.removeSaved(args[1])
	case "login":
		return g.loginWithArgs(args[1:])
	case "status":
		if len(args) == 2 && args[1] == "--json" {
			credsData, err := readAuth(g.activeCredsPath())
			if err != nil {
				return err
			}
			accountsData, _ := readAuth(g.activeAccountsPath())
			account, err := parseGeminiLogin(credsData, accountsData)
			if err != nil {
				return err
			}
			status, err := quotaForGeminiLogin(g, g.activeCredsPath(), account, usageClient, geminiDefaultBaseURL, geminiTokenEndpoint, discoverGeminiOAuthConfig)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(status)
		}
		return printGeminiStatuses(os.Stdout, g, usageClient)
	}
	return nil
}

func printGeminiStatuses(output io.Writer, g geminiStore, client *http.Client) error {
	accounts, err := g.listedAccounts()
	if err != nil {
		return err
	}
	if len(accounts) == 0 {
		_, err := parseGeminiLogin(nil, nil)
		return err
	}
	failed := 0
	for index, account := range accounts {
		if index > 0 {
			fmt.Fprintln(output)
		}
		fmt.Fprintf(output, "%s %s (%s)\n", accountMarker(account.id), account.label(account.id), account.id)
		credsPath := g.profileCredsPath(account.id)
		if account.id == "system" {
			credsPath = g.activeCredsPath()
		}
		status, err := quotaForGeminiLogin(g, credsPath, account.geminiLogin, client, geminiDefaultBaseURL, geminiTokenEndpoint, discoverGeminiOAuthConfig)
		if err != nil {
			fmt.Fprintf(output, "  Quota unavailable: %v\n", err)
			failed++
			continue
		}
		if status.Plan != "" {
			fmt.Fprintf(output, "  Plan: %s\n", status.Plan)
		}
		for _, w := range status.Windows {
			fmt.Fprintf(output, "  %s: %s %d%% remaining (%s)\n", w.Label, quotaProgressBar(w.Remaining), w.Remaining, formatResetIn(w.ResetAt, time.Now()))
		}
	}
	if failed != 0 {
		return fmt.Errorf("quota unavailable for %d of %d Gemini accounts", failed, len(accounts))
	}
	return nil
}
