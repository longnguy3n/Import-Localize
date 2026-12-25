// Command release tests the app and builds the files published on GitHub:
//
//	go run ./cmd/release
package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/tc-hib/winres"
	"github.com/tc-hib/winres/version"

	"importlocalize/internal/config"
	"importlocalize/internal/update"
)

const readme = `Import Localize
===============

1. Giải nén rồi chạy Import_Localize.exe. Không cần cài thêm phần mềm.
2. Lần đầu trên mỗi máy: Cài đặt, chọn OAuth Client JSON, rồi Đăng nhập Google.
3. Dán link bảng tính, chọn thư mục Unity locale, bấm Xem trước rồi ghi.

App tự kiểm tra bản mới trên GitHub và cập nhật sau khi bạn đồng ý.
Cài đặt và đăng nhập nằm trong %APPDATA%\Import Localize và được giữ khi cập nhật.
`

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "Lỗi:", err)
		os.Exit(1)
	}
}

func run(name string, args ...string) {
	fmt.Println(">", filepath.Base(name), args)
	command := exec.Command(name, args...)
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	must(command.Run())
}

// resources embeds the icon, version and Windows manifest into the next build.
func resources(path string) {
	raw, err := os.ReadFile("icon.png")
	must(err)
	image, err := png.Decode(bytes.NewReader(raw))
	must(err)
	icon, err := winres.NewIconFromResizedImage(image, nil)
	must(err)
	set := &winres.ResourceSet{}
	must(set.SetIcon(winres.Name("APPICON"), icon))
	set.SetManifest(winres.AppManifest{ExecutionLevel: winres.AsInvoker, DPIAwareness: winres.DPIPerMonitorV2,
		LongPathAware: true, UseCommonControlsV6: true})
	info := version.Info{}
	info.SetFileVersion(config.Version)
	info.SetProductVersion(config.Version)
	info.Set(version.LangDefault, version.ProductName, "Import Localize")
	info.Set(version.LangDefault, version.FileDescription, "Import Localize")
	set.SetVersionInfo(info)
	out, err := os.Create(path)
	must(err)
	must(set.WriteObject(out, winres.ArchAMD64))
	must(out.Close())
}

func main() {
	run("go", "vet", "./...")
	run("go", "test", "./...")

	root := filepath.Join("..", "release", "v"+config.Version)
	if _, err := os.Stat("go.mod"); err == nil {
		if _, err := os.Stat(filepath.Join("..", "go", "go.mod")); err != nil {
			root = filepath.Join("release", "v"+config.Version) // the module is the repository root
		}
	}
	app := filepath.Join(root, "Import_Localize")
	must(os.RemoveAll(root))
	must(os.MkdirAll(app, 0o755))
	resources("rsrc_windows_amd64.syso")
	exe := filepath.Join(app, update.ExeName)
	run("go", "build", "-trimpath", "-tags", "desktop,production", "-ldflags", "-s -w -H windowsgui", "-o", exe, ".")
	run(exe, "--self-test")

	manifest, _ := json.MarshalIndent(map[string]any{"app": "Import Localize", "version": config.Version,
		"built_at_utc": time.Now().UTC().Format(time.RFC3339), "oauth_client_bundled": false}, "", "  ")
	must(os.WriteFile(filepath.Join(app, "build_manifest.json"), manifest, 0o644))
	must(os.WriteFile(filepath.Join(app, "README_FIRST_RUN.txt"), []byte("\ufeff"+readme), 0o644))

	name := "Import_Localize_v" + config.Version + ".zip"
	archive, err := os.Create(filepath.Join(root, name))
	must(err)
	hash := sha256.New()
	bundle := zip.NewWriter(io.MultiWriter(archive, hash))
	must(bundle.AddFS(os.DirFS(app)))
	must(bundle.Close())
	must(archive.Close())
	must(os.WriteFile(filepath.Join(root, name+".sha256.txt"), fmt.Appendf(nil, "%x  %s\n", hash.Sum(nil), name), 0o644))
	info, err := os.Stat(filepath.Join(root, name))
	must(err)
	fmt.Printf("Đã tạo %s (%.1f MB)\n", filepath.Join(root, name), float64(info.Size())/1e6)
}
