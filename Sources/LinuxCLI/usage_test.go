package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func authFixture(tokenSuffix, email string) []byte {
	claims, _ := json.Marshal(map[string]string{"email": email})
	token := "fake." + base64.RawURLEncoding.EncodeToString(claims) + "." + tokenSuffix
	return []byte(fmt.Sprintf(`{"tokens":{"access_token":%q,"account_id":"workspace"}}`, token))
}

func TestQuotaRefreshRetriesOnce(t *testing.T) {
	for _, test := range []struct {
		name             string
		statuses         []int
		refreshes        int
		expectedHTTPFail httpStatus
	}{
		{"success", []int{200}, 0, 0},
		{"renew", []int{401, 200}, 1, 0},
		{"retry rejected", []int{401, 401}, 1, 401},
		{"forbidden", []int{403}, 0, 403},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			s := store{active: filepath.Join(dir, "auth.json"), root: dir}
			if err := writeAuth(s.active, authFixture("original", "user@example.test"), nil); err != nil {
				t.Fatal(err)
			}
			calls, refreshes := 0, 0
			client := &http.Client{Transport: transportFunc(func(request *http.Request) (*http.Response, error) {
				if calls >= len(test.statuses) {
					t.Fatal("unexpected quota request")
				}
				suffix := ".original"
				if calls > 0 {
					suffix = ".updated"
				}
				if request.URL.String() != usageURL || request.Header.Get("ChatGPT-Account-Id") != "workspace" ||
					!strings.HasSuffix(request.Header.Get("Authorization"), suffix) {
					t.Fatal("unexpected quota request metadata")
				}
				code := test.statuses[calls]
				calls++
				body := `{"rate_limit":{"primary_window":{"used_percent":"25","reset_at":1800000000000},"secondary_window":{"used_percent":10}}}`
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			result, err := fetchQuota(s, client, func(store, login) (login, error) {
				refreshes++
				return parseLogin(authFixture("updated", "user@example.test"))
			})
			if calls != len(test.statuses) || refreshes != test.refreshes {
				t.Fatalf("got %d requests and %d renewals", calls, refreshes)
			}
			if test.expectedHTTPFail != 0 {
				if err != test.expectedHTTPFail {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err != nil || result.Account != "user@example.test" ||
				result.Primary == nil || *result.Primary != (quotaWindow{75, time.Unix(1800000000, 0).Local().Format(time.RFC3339)}) ||
				result.Secondary == nil || result.Secondary.Remaining != 90 {
				t.Fatalf("unexpected quota: %+v, %v", result, err)
			}
		})
	}
}

func TestCodexRefreshValidatesBeforeWriting(t *testing.T) {
	for _, test := range []struct {
		name, suffix, email string
		success, saved      bool
	}{
		{"renew", "updated", "user@example.test", true, false},
		{"renew saved only", "updated", "user@example.test", true, true},
		{"unchanged token", "original", "user@example.test", false, false},
		{"different account", "updated", "other@example.test", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			s := store{active: filepath.Join(dir, "auth.json"), root: dir}
			original := authFixture("original", "user@example.test")
			updated := authFixture(test.suffix, test.email)
			path := s.active
			if test.saved {
				path = s.profilePath("f3cd6acf-4d44-4cfa-ad17-3f162d30ecc7")
				if err := writeAuth(s.active, authFixture("active", "active@example.test"), nil); err != nil {
					t.Fatal(err)
				}
			}
			if err := writeAuth(path, original, nil); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "updated.json"), updated, 0600); err != nil {
				t.Fatal(err)
			}
			fake := `#!/bin/sh
set -eu
test "$1" = '-c'
test "$2" = 'cli_auth_credentials_store="file"'
test "$3 $4 $5" = 'app-server --listen stdio://'
test -z "${OPENAI_API_KEY:-}"
test ! "$CODEX_HOME/auth.json" -ef "$ACTIVE_FIXTURE"
IFS= read -r request
case "$request" in (*'"method":"initialize"'*) ;; (*) exit 1 ;; esac
printf '%s\n' '{"id":1,"result":{}}'
IFS= read -r request
case "$request" in (*'"method":"initialized"'*) ;; (*) exit 1 ;; esac
IFS= read -r request
case "$request" in (*'"method":"account/read"'*'"refreshToken":true'*) ;; (*) exit 1 ;; esac
cp "$RENEWED_FIXTURE" "$CODEX_HOME/auth.json"
printf '%s\n' '{"id":2,"result":{"account":{"type":"chatgpt"}}}'
`
			if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(fake), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
			t.Setenv("OPENAI_API_KEY", "fixture-key")
			t.Setenv("ACTIVE_FIXTURE", s.active)
			t.Setenv("RENEWED_FIXTURE", filepath.Join(dir, "updated.json"))
			account, err := parseLogin(original)
			if err != nil {
				t.Fatal(err)
			}
			_, err = renewAt(s, path, account)
			if (err == nil) != test.success {
				t.Fatalf("unexpected renewal result: %v", err)
			}
			expected := original
			if test.success {
				expected = updated
			}
			data, err := readAuth(path)
			if err != nil || string(data) != string(expected) {
				t.Fatal("target credentials do not match expected contents")
			}
			if test.saved {
				current, err := readAuth(s.active)
				if err != nil || string(current) != string(authFixture("active", "active@example.test")) {
					t.Fatal("renewing a saved account modified the active login")
				}
			}
		})
	}
}

func TestStatusQueriesCurrentAndSavedAccounts(t *testing.T) {
	previousLocation := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	t.Cleanup(func() { time.Local = previousLocation })
	dir := t.TempDir()
	s := store{active: filepath.Join(dir, "auth.json"), root: dir}
	active := authFixture("active", "active@example.test")
	if err := writeAuth(s.active, active, nil); err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{active, authFixture("saved", "saved@example.test")} {
		account, err := parseLogin(data)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.archive(account); err != nil {
			t.Fatal(err)
		}
	}

	var queried []string
	client := &http.Client{Transport: transportFunc(func(request *http.Request) (*http.Response, error) {
		token := request.Header.Get("Authorization")
		account := token[strings.LastIndex(token, ".")+1:]
		if request.Header.Get("ChatGPT-Account-Id") != "workspace" {
			t.Fatal("missing account workspace")
		}
		status := http.StatusOK
		var body string
		switch request.URL.Path {
		case "/backend-api/wham/usage":
			queried = append(queried, account)
			if account == "active" {
				status = http.StatusForbidden
			}
			body = `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":25,"reset_at":1800000000}}}`
		case "/backend-api/wham/rate-limit-reset-credits":
			body = `{"available_count":1,"credits":[{"status":"available"},{"status":"available"},{"status":"used"}]}`
		case "/backend-api/subscriptions":
			if request.URL.Query().Get("account_id") != "workspace" {
				t.Fatal("missing subscription workspace")
			}
			body = `{"active_until":"2027-01-15T08:00:00.123Z"}`
		default:
			t.Fatal("unexpected quota endpoint")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	var output strings.Builder
	err := printAllStatuses(&output, s, client)
	lines := output.String()
	if !strings.HasPrefix(lines, "* active@example.test (system)\n") ||
		!strings.Contains(lines, "\n  saved@example.test (") || strings.Count(lines, "* ") != 1 {
		t.Fatalf("wrong account markers: %s", lines)
	}
	for _, expected := range []string{
		"Plan: pro", "Reset credits: 2", "Subscription expires: 2027-01-15 16:00:00 CST (+08:00)",
		"5-hour: [████████░░] 75% remaining (resets: 2027-01-15 16:00:00 CST (+08:00))",
	} {
		if !strings.Contains(lines, expected) {
			t.Fatalf("missing %q in status: %s", expected, lines)
		}
	}

	if strings.Join(queried, ",") != "active,saved" || err == nil || err.Error() != "quota unavailable for 1 of 2 accounts" {
		t.Fatalf("unexpected queried accounts or result: %v, %v", queried, err)
	}
}
