package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseGeminiLoginAndExtractOAuthConfig(t *testing.T) {
	creds := []byte(`{"access_token":"ya29.test","refresh_token":"1//ref","expiry_date":2000000000000}`)
	accounts := []byte(`{"active":"dev@example.com"}`)

	login, err := parseGeminiLogin(creds, accounts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if login.email != "dev@example.com" || login.accessToken != "ya29.test" {
		t.Fatalf("unexpected login parsed: %+v", login)
	}

	cfg, ok := extractGeminiOAuthConfig("const OAUTH_CLIENT_ID = 'cid'; const OAUTH_CLIENT_SECRET = \"csec\";")
	if !ok || cfg.clientID != "cid" || cfg.clientSecret != "csec" {
		t.Fatalf("failed to extract oauth config: %+v, ok=%v", cfg, ok)
	}
}

func TestGeminiStoreImportAndSwitch(t *testing.T) {
	root := t.TempDir()
	systemHome := filepath.Join(root, "system-gemini")
	if err := os.MkdirAll(systemHome, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GEMINI_HOME", systemHome)

	writeFile := func(dir, name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(systemHome, "oauth_creds.json", `{"access_token":"tok-a","refresh_token":"ref-a","expiry_date":2000000000000}`)
	writeFile(systemHome, "google_accounts.json", `{"active":"a@example.com"}`)

	g := newGeminiStore(store{root: filepath.Join(root, "app")})
	accA, err := parseGeminiLogin(
		[]byte(`{"access_token":"tok-a","refresh_token":"ref-a","expiry_date":2000000000000}`),
		[]byte(`{"active":"a@example.com"}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	idA, err := g.archive(accA)
	if err != nil {
		t.Fatal(err)
	}

	writeFile(systemHome, "oauth_creds.json", `{"access_token":"tok-b","refresh_token":"ref-b","expiry_date":2000000000000}`)
	writeFile(systemHome, "google_accounts.json", `{"active":"b@example.com"}`)

	accounts, err := g.listedAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 2 {
		t.Fatalf("expected 2 accounts, got %d", len(accounts))
	}

	switched, err := g.activate(idA)
	if err != nil {
		t.Fatal(err)
	}
	if switched.email != "a@example.com" {
		t.Fatalf("expected a@example.com, got %s", switched.email)
	}
	if err := g.removeSaved(idA); err == nil {
		t.Fatalf("expected error removing active gemini account")
	}
}

func TestFetchGeminiStatusAnd401Refresh(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "refreshed-token",
				"expires_in":   3600,
			})
		case "/v1internal:loadCodeAssist":
			calls++
			if r.Header.Get("Authorization") == "Bearer expired-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"cloudaicompanionProject": "proj-123",
				"paidTier":                map[string]string{"name": "Google AI Pro"},
			})
		case "/v1internal:retrieveUserQuota":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"buckets": []map[string]any{
					{"modelId": "gemini-2.5-pro", "remainingFraction": 0.75, "resetTime": "2099-01-01T00:00:00Z"},
					{"modelId": "gemini-2.5-flash", "remainingFraction": 0.90, "resetTime": "2099-01-01T00:00:00Z"},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	credsPath := filepath.Join(dir, "oauth_creds.json")
	credsData := []byte(`{"access_token":"expired-token","refresh_token":"ref-1","expiry_date":2000000000000}`)
	if err := os.WriteFile(credsPath, credsData, 0600); err != nil {
		t.Fatal(err)
	}
	login, err := parseGeminiLogin(credsData, []byte(`{"active":"user@example.com"}`))
	if err != nil {
		t.Fatal(err)
	}

	g := geminiStore{root: dir, activeHome: dir}
	status, err := quotaForGeminiLogin(
		g,
		credsPath,
		login,
		server.Client(),
		server.URL,
		server.URL+"/token",
		func() (geminiOAuthConfig, error) {
			return geminiOAuthConfig{clientID: "cid", clientSecret: "csec"}, nil
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls != 2 || status.Plan != "Google AI Pro" || len(status.Windows) != 2 {
		t.Fatalf("unexpected status: %+v (calls=%d)", status, calls)
	}
	if status.Windows[0].Label != "Pro" || status.Windows[0].Remaining != 75 {
		t.Fatalf("unexpected primary window: %+v", status.Windows[0])
	}
}

func TestParseAntigravityUsage(t *testing.T) {
	payload := []byte(`{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [{
					"name": "Gemini Models",
					"buckets": [
						{"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 0.1137, "reset_time": "2099-01-02T00:00:00Z"},
						{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.711, "reset_time": "2099-01-01T05:00:00Z"}
					]
				}]
			}
		}
	}`)

	status, err := parseAntigravityUsage(payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status.Provider != "antigravity" || len(status.Windows) != 2 {
		t.Fatalf("unexpected status: %+v", status)
	}
	if status.Windows[0].Label != "5-hour" || status.Windows[0].Remaining != 71 {
		t.Fatalf("unexpected first window: %+v", status.Windows[0])
	}
	if status.Windows[1].Label != "Weekly" || status.Windows[1].Remaining != 11 {
		t.Fatalf("unexpected second window: %+v", status.Windows[1])
	}
}

func TestQuotaProgressBarAndProviderFlag(t *testing.T) {
	if got := quotaProgressBar(0); got != "[░░░░░░░░░░]" {
		t.Fatalf("unexpected 0%% bar: %s", got)
	}
	if got := quotaProgressBar(70); got != "[███████░░░]" {
		t.Fatalf("unexpected 70%% bar: %s", got)
	}
	if got := quotaProgressBar(100); got != "[██████████]" {
		t.Fatalf("unexpected 100%% bar: %s", got)
	}

	provider, explicit, args, err := parseProviderFlag([]string{"status"})
	if err != nil || provider != "codex" || explicit || len(args) != 1 {
		t.Fatalf("unexpected default flag parse: provider=%s explicit=%v args=%v err=%v", provider, explicit, args, err)
	}
	provider, explicit, args, err = parseProviderFlag([]string{"status", "-p", "antigravity"})
	if err != nil || provider != "antigravity" || !explicit || len(args) != 1 {
		t.Fatalf("unexpected explicit flag parse: provider=%s explicit=%v args=%v err=%v", provider, explicit, args, err)
	}

	now := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	if got := formatResetIn("2026-12-16T16:35:00Z", now); got != "Resets in 1h 35m" {
		t.Fatalf("unexpected short reset format: %s", got)
	}
	if got := formatResetIn("2026-12-20T09:00:00Z", now); got != "Resets in 3d 18h" {
		t.Fatalf("unexpected day reset format: %s", got)
	}
}

func TestAntigravityStoreImportAndSwitch(t *testing.T) {
	root := t.TempDir()
	systemHome := filepath.Join(root, "system-agy")
	if err := os.MkdirAll(systemHome, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_HOME", systemHome)

	if err := os.WriteFile(filepath.Join(systemHome, agyTokenFileName), []byte(`{"id_token_email":"agy1@example.com","token":"t1"}`), 0600); err != nil {
		t.Fatal(err)
	}

	a := newAntigravityStore(store{root: filepath.Join(root, "app")})
	login1, err := parseAntigravityLogin([]byte(`{"id_token_email":"agy1@example.com","token":"t1"}`))
	if err != nil {
		t.Fatal(err)
	}
	id1, err := a.archive(login1)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(systemHome, agyTokenFileName), []byte(`{"email":"agy2@example.com","token":"t2"}`), 0600); err != nil {
		t.Fatal(err)
	}

	accounts, err := a.listedAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 2 {
		t.Fatalf("expected 2 antigravity accounts, got %d", len(accounts))
	}

	switched, err := a.activate(id1)
	if err != nil {
		t.Fatal(err)
	}
	if switched.email != "agy1@example.com" {
		t.Fatalf("expected agy1@example.com, got %s", switched.email)
	}
	if err := a.removeSaved(id1); err == nil {
		t.Fatalf("expected error removing active antigravity account")
	}
}
