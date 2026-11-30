package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func updateTestClient(handler http.HandlerFunc) *http.Client {
	return &http.Client{Transport: transportFunc(func(request *http.Request) (*http.Response, error) {
		recorder := httptest.NewRecorder()
		handler(recorder, request)
		return recorder.Result(), nil
	})}
}

func TestUpdateChannelsAndCheck(t *testing.T) {
	client := updateTestClient(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/releases" {
			t.Error("update check attempted to download an asset")
			http.NotFound(w, r)
			return
		}
		assets := `[{"name":"codex-usage-linux"},{"name":"codex-usage-linux.sha256"}]`
		fmt.Fprintf(w, `[
			{"tag_name":"v2.0.0","assets":%s,"draft":true},
			{"tag_name":"v1.9.0","assets":[]},
			{"tag_name":"v1.2.0-beta.9","assets":%s,"prerelease":true},
			{"tag_name":"v1.1.0","assets":%s},
			{"tag_name":"v1.2.0-beta.10","assets":%s,"prerelease":true},
			{"tag_name":"v1.0.9","assets":%s}
		]`, assets, assets, assets, assets, assets)
	})

	u := updater{client: client, api: "https://fixture.test/releases"}
	current, _ := parseReleaseVersion("v1.0.0")
	for _, test := range []struct {
		beta bool
		want string
	}{{false, "v1.1.0"}, {true, "v1.2.0-beta.10"}} {
		latest, err := u.latest(test.beta)
		if err != nil || latest.tag != test.want {
			t.Fatalf("wrong channel release: %s, %v", latest.tag, err)
		}
		if err := u.apply(current, updateOptions{beta: test.beta, check: true}, func() (string, os.FileInfo, error) {
			t.Fatal("check attempted to locate the installed executable")
			return "", nil, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	newer, _ := parseReleaseVersion("v1.2.0")
	if err := u.apply(newer, updateOptions{beta: true}, func() (string, os.FileInfo, error) {
		t.Fatal("update attempted to downgrade to a beta")
		return "", nil, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateReplace(t *testing.T) {
	valid := makeELF()
	for _, test := range []struct {
		name                     string
		payload                  []byte
		badDigest, downloadFails bool
		wantError                string
	}{
		{name: "success", payload: valid},
		{name: "checksum mismatch", payload: valid, badDigest: true, wantError: "SHA256"},
		{name: "non-ELF", payload: []byte("#!/bin/sh\n"), wantError: "ELF"},
		{name: "download failure", downloadFails: true, wantError: "HTTP 503"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			authDir := t.TempDir()
			t.Setenv("CODEX_HOME", authDir)
			t.Setenv("XDG_DATA_HOME", authDir)
			authPath := filepath.Join(authDir, "auth.json")
			credential := []byte("unchanged credential fixture")
			if err := os.WriteFile(authPath, credential, 0600); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "cu")
			old := []byte("old executable")
			if err := os.WriteFile(path, old, 0750); err != nil {
				t.Fatal(err)
			}
			original, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			client := updateTestClient(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/download/v1.1.0/codex-usage-linux.sha256":
					digest := sha256.Sum256(test.payload)
					if test.badDigest {
						digest[0] ^= 1
					}
					fmt.Fprintf(w, "%x  codex-usage-linux\n", digest)
				case "/download/v1.1.0/codex-usage-linux":
					if test.downloadFails {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					w.Write(test.payload)
				default:
					t.Errorf("unexpected download path: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			u := updater{client: client, downloads: "https://fixture.test/download"}
			release, _ := parseReleaseVersion("v1.1.0")
			err = u.replace(path, original, release)
			want := test.payload
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("wrong error: %v", err)
				}
				want = old
			} else if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("wrong executable contents: %v", err)
			}
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != original.Mode().Perm() ||
				os.SameFile(original, info) != (test.wantError != "") {
				t.Fatalf("wrong executable permissions or inode: %v", err)
			}
			auth, err := os.ReadFile(authPath)
			if err != nil || !bytes.Equal(auth, credential) {
				t.Fatal("update modified the credential fixture")
			}
			if _, err := os.Stat(filepath.Join(authDir, "CodexUsage")); !os.IsNotExist(err) {
				t.Fatal("update touched the account store")
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("temporary update files remained: %v", err)
			}
		})
	}
}

// Minimal ELF metadata for an x86_64 executable with one executable load segment.
func makeELF() []byte {
	data := make([]byte, 120)
	copy(data, "\x7fELF\x02\x01\x01")
	binary.LittleEndian.PutUint16(data[16:], 2)
	binary.LittleEndian.PutUint16(data[18:], 62)
	binary.LittleEndian.PutUint32(data[20:], 1)
	binary.LittleEndian.PutUint64(data[24:], 0x400000)
	binary.LittleEndian.PutUint64(data[32:], 64)
	binary.LittleEndian.PutUint16(data[52:], 64)
	binary.LittleEndian.PutUint16(data[54:], 56)
	binary.LittleEndian.PutUint16(data[56:], 1)
	binary.LittleEndian.PutUint32(data[64:], 1)
	binary.LittleEndian.PutUint32(data[68:], 5)
	binary.LittleEndian.PutUint64(data[80:], 0x400000)
	binary.LittleEndian.PutUint64(data[96:], uint64(len(data)))
	return data
}
