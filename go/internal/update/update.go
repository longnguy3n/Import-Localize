// Package update installs new versions published on GitHub Releases.
package update

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const (
	Repository = "longnguy3n/Import-Localize"
	ExeName    = "Import_Localize.exe"
	zipPrefix  = "Import_Localize_v"
	sizeLimit  = 500 << 20
)

// latestURL replaces the GitHub address in test builds.
var latestURL string

var repositoryName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// NormalizeRepository accepts owner/name or its GitHub address; empty means the default.
func NormalizeRepository(text string) (string, error) {
	text = strings.Trim(strings.TrimPrefix(strings.TrimSpace(text), "https://github.com/"), "/")
	text = strings.TrimSuffix(text, ".git")
	if text == "" {
		return Repository, nil
	}
	if !repositoryName.MatchString(text) {
		return "", errors.New("Kho cập nhật phải có dạng owner/repository, ví dụ longnguy3n/Import-Localize.")
	}
	return text, nil
}

type Release struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
	Page    string `json:"page"`
	Newer   bool   `json:"newer"`

	zipName, zipURL, sumURL string
}

type Updater struct {
	API   string
	HTTP  *http.Client
	Cache string // download folder, outside the installation
}

func New(cache string) *Updater {
	return &Updater{latestURL, &http.Client{Timeout: 10 * time.Minute}, cache}
}

var versionText = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)

// newer compares plain x.y.z versions; anything else is never offered.
func newer(candidate, current string) (bool, error) {
	a, b := versionText.FindStringSubmatch(candidate), versionText.FindStringSubmatch(current)
	if a == nil || b == nil {
		return false, fmt.Errorf("Phiên bản không hợp lệ: %s", candidate)
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y, nil
		}
	}
	return false, nil
}

func (u *Updater) get(ctx context.Context, url string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "import-localize")
	response, err := u.HTTP.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Không thể kết nối GitHub để cập nhật.")
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("GitHub từ chối yêu cầu cập nhật (HTTP %d).", response.StatusCode)
	}
	return response, nil
}

func (u *Updater) Latest(ctx context.Context, repository, current string) (*Release, error) {
	address := u.API
	if address == "" {
		repository, err := NormalizeRepository(repository)
		if err != nil {
			return nil, err
		}
		address = "https://api.github.com/repos/" + repository + "/releases/latest"
	}
	response, err := u.get(ctx, address)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var body struct {
		Tag    string `json:"tag_name"`
		Body   string `json:"body"`
		Page   string `json:"html_url"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&body); err != nil {
		return nil, errors.New("Phản hồi cập nhật từ GitHub không hợp lệ.")
	}
	r := &Release{Version: strings.TrimLeft(body.Tag, "vV"), Notes: body.Body, Page: body.Page}
	if r.Newer, err = newer(r.Version, current); err != nil {
		return nil, err
	}
	r.zipName = zipPrefix + r.Version + ".zip"
	for _, asset := range body.Assets {
		switch {
		case strings.EqualFold(asset.Name, r.zipName):
			r.zipURL = asset.URL
		case strings.EqualFold(asset.Name, r.zipName+".sha256.txt"):
			r.sumURL = asset.URL
		}
	}
	if r.zipURL == "" || r.sumURL == "" {
		return nil, fmt.Errorf("Release %s thiếu %s hoặc file .sha256.txt đi kèm.", body.Tag, r.zipName)
	}
	return r, nil
}

var sumText = regexp.MustCompile(`(?i)\b[0-9a-f]{64}\b`)

// Download verifies the archive and returns the path of the extracted new executable.
func (u *Updater) Download(ctx context.Context, r *Release, progress func(percent int, message string)) (string, error) {
	dir := filepath.Join(u.Cache, "v"+r.Version)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	response, err := u.get(ctx, r.sumURL)
	if err != nil {
		return "", err
	}
	text, err := io.ReadAll(io.LimitReader(response.Body, 4096))
	response.Body.Close()
	want := strings.ToLower(sumText.FindString(string(text)))
	if err != nil || want == "" {
		return "", errors.New("File checksum của bản cập nhật không chứa SHA-256 hợp lệ.")
	}
	if response, err = u.get(ctx, r.zipURL); err != nil {
		return "", err
	}
	defer response.Body.Close()
	archive := filepath.Join(dir, "update.zip")
	file, err := os.Create(archive)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	counter := &meter{total: response.ContentLength, report: progress}
	n, err := io.Copy(io.MultiWriter(file, hash, counter), io.LimitReader(response.Body, sizeLimit+1))
	if err = errors.Join(err, file.Close()); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("Không thể tải bản cập nhật: %w", err)
	}
	if n > sizeLimit || hex.EncodeToString(hash.Sum(nil)) != want {
		return "", errors.New("Checksum SHA-256 không khớp. File cập nhật có thể bị hỏng hoặc bị thay đổi.")
	}
	progress(95, "Đang giải nén bản cập nhật…")
	return extract(archive, filepath.Join(dir, ExeName))
}

type meter struct {
	total, done int64
	report      func(int, string)
	last        int
}

func (m *meter) Write(p []byte) (int, error) {
	m.done += int64(len(p))
	if m.total > 0 {
		if percent := int(m.done * 90 / m.total); percent != m.last {
			m.last = percent
			m.report(percent, fmt.Sprintf("Đang tải bản cập nhật: %.1f/%.1f MB", float64(m.done)/1e6, float64(m.total)/1e6))
		}
	}
	return len(p), nil
}

// extract writes only the single executable, whatever paths the archive contains.
func extract(archive, target string) (string, error) {
	bundle, err := zip.OpenReader(archive)
	if err != nil {
		return "", errors.New("ZIP cập nhật bị hỏng.")
	}
	defer bundle.Close()
	var found *zip.File
	for _, file := range bundle.File {
		if filepath.Base(filepath.FromSlash(file.Name)) == ExeName && file.Mode().IsRegular() {
			if found != nil {
				return "", errors.New("ZIP cập nhật chứa nhiều Import_Localize.exe.")
			}
			found = file
		}
	}
	if found == nil {
		return "", errors.New("ZIP cập nhật không chứa Import_Localize.exe.")
	}
	in, err := found.Open()
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.Create(target)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, io.LimitReader(in, sizeLimit))
	return target, errors.Join(err, out.Close())
}

// Replace swaps an executable that may be running. Windows allows renaming it, not overwriting it.
func Replace(fresh, target string) error {
	in, err := os.ReadFile(fresh)
	if err != nil {
		return err
	}
	staged, old := target+".new", target+".old"
	if err := os.WriteFile(staged, in, 0o755); err != nil {
		os.Remove(staged)
		return err
	}
	os.Remove(old)
	if err := os.Rename(target, old); err != nil {
		os.Remove(staged)
		return err
	}
	if err := os.Rename(staged, target); err != nil {
		return errors.Join(err, os.Rename(old, target), os.Remove(staged))
	}
	return nil
}

// Clean removes what a previous Replace left behind.
func Clean(target string) { os.Remove(target + ".old") }

const InstallFlag = "--install-update"

// Install checks that the new version runs, then replaces target, asking for
// administrator rights only when the folder requires them.
func Install(fresh, target string) error {
	if err := selfTest(fresh); err != nil {
		return err
	}
	err := Replace(fresh, target)
	if errors.Is(err, os.ErrPermission) {
		err = elevated(fresh, InstallFlag+" "+windows.EscapeArg(target))
	}
	if err != nil {
		return fmt.Errorf("Không thể cài bản cập nhật: %w", err)
	}
	return nil
}

func selfTest(exe string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, exe, "--self-test").Run(); err != nil {
		return fmt.Errorf("Bản mới không chạy được trên máy này nên chưa cài: %w", err)
	}
	return nil
}

func elevated(exe, args string) error {
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	parameters, err := windows.UTF16PtrFromString(args)
	if err != nil {
		return err
	}
	if err := windows.ShellExecute(0, verb, file, parameters, nil, windows.SW_HIDE); err != nil {
		return errors.New("chưa được cấp quyền quản trị.")
	}
	// ShellExecute returns no process handle, so wait for the helper's receipt.
	receipt := exe + ".done"
	for range 240 {
		if text, err := os.ReadFile(receipt); err == nil && len(text) > 0 {
			os.Remove(receipt)
			if string(text) != "ok" {
				return errors.New(string(text))
			}
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("trình cài đặt không phản hồi.")
}

// RunHelper is the elevated half of Install, executed by the new version itself.
func RunHelper(self, target string) int {
	message := "ok"
	if err := Replace(self, target); err != nil {
		message = err.Error()
	}
	os.WriteFile(self+".tmp", []byte(message), 0o644)
	os.Rename(self+".tmp", self+".done")
	if message != "ok" {
		return 1
	}
	return 0
}
