package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseAntigravityUsage(t *testing.T) {
	payload := []byte(`{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [{
					"name": "Models",
					"buckets": [
						{"id": "weekly", "window": "weekly", "remaining_fraction": 0.1137, "reset_time": "2099-01-02T00:00:00Z"},
						{"id": "5h", "window": "5h", "remaining_fraction": 0.711, "reset_time": "2099-01-01T05:00:00Z"}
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

func TestParseAntigravityUsageMultiGroupOrdering(t *testing.T) {
	payload := []byte(`{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Claude and GPT models",
						"buckets": [
							{"id": "3p-weekly", "window": "weekly", "remaining_fraction": 1},
							{"id": "3p-5h", "window": "5h", "remaining_fraction": 1}
						]
					},
					{
						"name": "Gemini Models",
						"buckets": [
							{"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 0.999, "reset_time": "2099-01-08T00:00:00Z"},
							{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.996, "reset_time": "2099-01-01T05:00:00Z"}
						]
					}
				]
			}
		}
	}`)

	status, err := parseAntigravityUsage(payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantLabels := []string{
		"Gemini Models (5-hour)",
		"Gemini Models (Weekly)",
		"Claude and GPT models (5-hour)",
		"Claude and GPT models (Weekly)",
	}
	if len(status.Windows) != len(wantLabels) {
		t.Fatalf("expected %d windows, got %+v", len(wantLabels), status.Windows)
	}
	for i, want := range wantLabels {
		if status.Windows[i].Label != want {
			t.Fatalf("window[%d]: got %q, want %q", i, status.Windows[i].Label, want)
		}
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
	if got := formatResetIn("", now); got != "" {
		t.Fatalf("expected empty reset format for empty input, got %q", got)
	}
	if got := formatResetIn("1970-01-01T00:00:00Z", now); got != "" {
		t.Fatalf("expected empty reset format for unix epoch, got %q", got)
	}

	var out bytes.Buffer
	printQuotaLine(&out, "  Claude and GPT models (5-hour)", 100, "", now)
	if got, want := out.String(), "  Claude and GPT models (5-hour): [██████████] 100% remaining\n"; got != want {
		t.Fatalf("unexpected quota line without reset: got %q, want %q", got, want)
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

	if err := os.WriteFile(filepath.Join(systemHome, agyTokenFileName), []byte(`{"id_token_email":"agy2@example.com","token":"t2"}`), 0600); err != nil {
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
	if err := a.switchTargetAvailable(id1); err != nil {
		t.Fatalf("expected valid switch target, got %v", err)
	}
	if err := a.switchTargetAvailable("missing"); err == nil {
		t.Fatalf("expected error for missing switch target")
	}
}

func TestAntigravityStoreLegacyTokenFileName(t *testing.T) {
	root := t.TempDir()
	systemHome := filepath.Join(root, "system-agy")
	if err := os.MkdirAll(systemHome, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_HOME", systemHome)

	legacyPath := filepath.Join(systemHome, agyLegacyTokenFileName)
	if err := os.WriteFile(legacyPath, []byte(`{"id_token_email":"legacy@example.com","token":"t-legacy"}`), 0600); err != nil {
		t.Fatal(err)
	}

	a := newAntigravityStore(store{root: filepath.Join(root, "app")})
	accounts, err := a.listedAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 || accounts[0].email != "legacy@example.com" {
		t.Fatalf("expected legacy account, got %+v", accounts)
	}

	other, err := parseAntigravityLogin([]byte(`{"id_token_email":"other@example.com","token":"t-other"}`))
	if err != nil {
		t.Fatal(err)
	}
	idOther, err := a.archive(other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.activate(idOther); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "other@example.com") {
		t.Fatalf("expected switch to update legacy token file, got %s", string(data))
	}
}

func TestValidateSwitchArgs(t *testing.T) {
	if err := validateArgs([]string{"switch", "abc"}); err != nil {
		t.Fatalf("expected switch <id> to be valid, got %v", err)
	}
	if err := validateArgs([]string{"switch", "abc", "--close-codex"}); err == nil {
		t.Fatalf("expected removed --close-codex flag to fail validation")
	}
	if err := validateArgs([]string{"switch", "abc", "--close-agy"}); err == nil {
		t.Fatalf("expected removed --close-agy flag to fail validation")
	}
}

func TestIndentWriter(t *testing.T) {
	var out bytes.Buffer
	iw := newIndentWriter(&out, "  ")
	_, _ = iw.Write([]byte("* a@example.com\n  5-hour: 100%\n\n  b@example.com\n"))
	want := "  * a@example.com\n    5-hour: 100%\n\n    b@example.com\n"
	if got := out.String(); got != want {
		t.Fatalf("unexpected indented output:\ngot:\n%q\nwant:\n%q", got, want)
	}
}

func TestResolveProviderForAccountIDAndAllAccounts(t *testing.T) {
	root := t.TempDir()
	codexHome := filepath.Join(root, "codex-home")
	agyHome := filepath.Join(root, "agy-home")
	appRoot := filepath.Join(root, "store")
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(agyHome, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_HOME", agyHome)

	s := store{root: appRoot, active: filepath.Join(codexHome, "auth.json")}
	codexSaved, err := parseLogin([]byte(`{"tokens":{"access_token":"header.eyJlbWFpbCI6ImNvZGV4QGV4YW1wbGUuY29tIn0.sig","account_id":"ws1"}}`))
	if err != nil {
		t.Fatal(err)
	}
	codexID, err := s.archive(codexSaved)
	if err != nil {
		t.Fatal(err)
	}

	a := newAntigravityStore(s)
	agySaved, err := parseAntigravityLogin([]byte(`{"id_token_email":"agy@example.com","token":"t2"}`))
	if err != nil {
		t.Fatal(err)
	}
	agyID, err := a.archive(agySaved)
	if err != nil {
		t.Fatal(err)
	}

	if got, err := resolveProviderForAccountID(s, a, codexID); err != nil || got != "codex" {
		t.Fatalf("expected codex for %s, got %q err=%v", codexID, got, err)
	}
	if got, err := resolveProviderForAccountID(s, a, agyID); err != nil || got != "antigravity" {
		t.Fatalf("expected antigravity for %s, got %q err=%v", agyID, got, err)
	}
	if _, err := resolveProviderForAccountID(s, a, "missing-id"); err == nil {
		t.Fatalf("expected error for unknown account ID")
	}

	var out bytes.Buffer
	if err := printAllProviderAccounts(&out, s); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "Codex\n") || !strings.Contains(text, "Antigravity\n") || !strings.Contains(text, agyID) {
		t.Fatalf("unexpected aggregated accounts output:\n%s", text)
	}
}

func TestSelectLoginProvider(t *testing.T) {
	var out bytes.Buffer
	got, err := selectLoginProvider(strings.NewReader("1\n"), &out)
	if err != nil || got != "codex" {
		t.Fatalf("expected codex, got %q err=%v", got, err)
	}
	got, err = selectLoginProvider(strings.NewReader("2\n"), &out)
	if err != nil || got != "antigravity" {
		t.Fatalf("expected antigravity, got %q err=%v", got, err)
	}
	if _, err := selectLoginProvider(strings.NewReader("\n"), &out); err == nil {
		t.Fatalf("expected error on empty selection")
	}
	if _, err := selectLoginProvider(strings.NewReader("3\n"), &out); err == nil {
		t.Fatalf("expected error on invalid selection")
	}
}
