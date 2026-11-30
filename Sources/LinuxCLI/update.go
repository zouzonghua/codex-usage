package main

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	updateRepo  = "zouzonghua/codex-usage"
	updateAsset = "codex-usage-linux"
)

var version = "dev" // Set by the release build.
var releaseTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-beta\.([1-9][0-9]*))?$`)

type releaseVersion struct {
	tag     string
	numbers [4]uint64
	beta    bool
}

func parseReleaseVersion(tag string) (releaseVersion, bool) {
	parts := releaseTag.FindStringSubmatch(tag)
	if parts == nil {
		return releaseVersion{}, false
	}
	v := releaseVersion{tag: tag, beta: parts[5] != ""}
	for i, part := range []string{parts[1], parts[2], parts[3], parts[5]} {
		if part == "" {
			continue
		}
		number, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return releaseVersion{}, false
		}
		v.numbers[i] = number
	}
	return v, true
}

func (v releaseVersion) newerThan(other releaseVersion) bool {
	for i := 0; i < 3; i++ {
		if v.numbers[i] != other.numbers[i] {
			return v.numbers[i] > other.numbers[i]
		}
	}
	if v.beta != other.beta {
		return !v.beta
	}
	return v.numbers[3] > other.numbers[3]
}

type updateOptions struct {
	beta, check bool
}

func parseUpdateOptions(args []string) (updateOptions, error) {
	var options updateOptions
	for _, arg := range args {
		switch {
		case arg == "--beta" && !options.beta:
			options.beta = true
		case arg == "--check" && !options.check:
			options.check = true
		default:
			return options, errors.New("invalid update option; run update --help")
		}
	}
	return options, nil
}

type updater struct {
	client         *http.Client
	api, downloads string
}

func (u updater) open(url string) (io.ReadCloser, error) {
	response, err := u.client.Get(url)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("update request failed (HTTP %d)", response.StatusCode)
	}
	return response.Body, nil
}

func (u updater) latest(beta bool) (releaseVersion, error) {
	var latest releaseVersion
	for page := 1; ; page++ {
		var releases []struct {
			Tag    string `json:"tag_name"`
			Draft  bool   `json:"draft"`
			Beta   bool   `json:"prerelease"`
			Assets []struct {
				Name string `json:"name"`
			} `json:"assets"`
		}
		body, err := u.open(fmt.Sprintf("%s?per_page=100&page=%d", u.api, page))
		if err != nil {
			return latest, err
		}
		err = json.NewDecoder(io.LimitReader(body, 8<<20)).Decode(&releases)
		body.Close()
		if err != nil {
			return latest, fmt.Errorf("invalid GitHub release list: %w", err)
		}
		for _, release := range releases {
			v, ok := parseReleaseVersion(release.Tag)
			if !ok || release.Draft || release.Beta != beta || v.beta != beta {
				continue
			}
			var binary, checksum bool
			for _, asset := range release.Assets {
				binary = binary || asset.Name == updateAsset
				checksum = checksum || asset.Name == updateAsset+".sha256"
			}
			if binary && checksum && (latest.tag == "" || v.newerThan(latest)) {
				latest = v
			}
		}
		if len(releases) < 100 {
			break
		}
	}
	if latest.tag == "" {
		return latest, errors.New("no published release has both Linux update assets for this channel")
	}
	return latest, nil
}

func (u updater) replace(path string, running os.FileInfo, release releaseVersion) error {
	current, err := os.Open(path)
	if err != nil {
		return err
	}
	defer current.Close()
	if err := syscall.Flock(int(current.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("could not lock the executable for update: %w", err)
	}
	original, err := current.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(running, original) {
		return errors.New("the executable changed since it was launched; run the installed command again")
	}
	if !original.Mode().IsRegular() || original.Mode().Perm()&0111 == 0 {
		return errors.New("update target is not a regular executable")
	}

	url := u.downloads + "/" + release.tag + "/" + updateAsset
	checksum, err := u.open(url + ".sha256")
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(checksum, 4097))
	checksum.Close()
	if err != nil {
		return err
	}
	fields := strings.Fields(string(raw))
	if len(raw) > 4096 || len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != updateAsset {
		return errors.New("invalid SHA256 file")
	}
	expected, err := hex.DecodeString(fields[0])
	if err != nil || len(expected) != sha256.Size {
		return errors.New("invalid SHA256 digest")
	}

	staged, err := os.CreateTemp(filepath.Dir(path), ".cu-update-")
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	defer staged.Close()
	body, err := u.open(url)
	if err != nil {
		return err
	}
	hash := sha256.New()
	const maxBinarySize = 64 << 20
	size, err := io.Copy(io.MultiWriter(staged, hash), io.LimitReader(body, maxBinarySize+1))
	body.Close()
	if err != nil {
		return err
	}
	if size > maxBinarySize || !bytes.Equal(hash.Sum(nil), expected) {
		return errors.New("download failed SHA256 or size validation")
	}
	binary, err := elf.NewFile(staged)
	if err != nil || binary.Class != elf.ELFCLASS64 || binary.Machine != elf.EM_X86_64 ||
		binary.Type != elf.ET_EXEC || !staticEntryPoint(binary) {
		return errors.New("download is not a static Linux x86_64 ELF executable")
	}
	if err := staged.Chmod(original.Mode().Perm()); err != nil {
		return err
	}
	if err := staged.Sync(); err != nil {
		return err
	}
	if err := staged.Close(); err != nil {
		return err
	}
	observed, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(original, observed) || original.Size() != observed.Size() || !original.ModTime().Equal(observed.ModTime()) {
		return errors.New("the executable changed during the update; retry")
	}
	return os.Rename(staged.Name(), path)
}

func staticEntryPoint(binary *elf.File) bool {
	executableEntry := false
	for _, program := range binary.Progs {
		if program.Type == elf.PT_INTERP {
			return false
		}
		if program.Type == elf.PT_LOAD && program.Flags&elf.PF_X != 0 &&
			binary.Entry >= program.Vaddr && binary.Entry-program.Vaddr < program.Filesz {
			executableEntry = true
		}
	}
	return executableEntry
}

func runUpdate(args []string) error {
	options, err := parseUpdateOptions(args)
	if err != nil {
		return err
	}
	current, ok := parseReleaseVersion(version)
	if !ok {
		return errors.New("this build has no release version; install a tagged release before self-updating")
	}
	u := updater{
		client: &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" || len(via) >= 10 {
				return errors.New("invalid update redirect")
			}
			return nil
		}},
		api:       "https://api.github.com/repos/" + updateRepo + "/releases",
		downloads: "https://github.com/" + updateRepo + "/releases/download",
	}
	return u.apply(current, options, currentExecutable)
}

func currentExecutable() (string, os.FileInfo, error) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return "", nil, errors.New("self-update requires Linux x86_64")
	}
	path, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, err
	}
	running, err := os.Stat("/proc/self/exe")
	return path, running, err
}

func (u updater) apply(current releaseVersion, options updateOptions, executable func() (string, os.FileInfo, error)) error {
	latest, err := u.latest(options.beta)
	if err != nil {
		return err
	}
	if !latest.newerThan(current) {
		fmt.Printf("No newer release available (installed %s, channel latest %s).\n", current.tag, latest.tag)
		return nil
	}
	if options.check {
		fmt.Printf("Update available: %s → %s\n", current.tag, latest.tag)
		return nil
	}
	path, running, err := executable()
	if err != nil {
		return err
	}
	if err := u.replace(path, running, latest); err != nil {
		return err
	}
	fmt.Printf("Updated %s → %s\n", current.tag, latest.tag)
	return nil
}
