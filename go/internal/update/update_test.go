package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func bundle(t *testing.T, names ...string) []byte {
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, name := range names {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte("new " + name))
	}
	w.Close()
	return out.Bytes()
}

func serve(t *testing.T, version string, archive []byte, sum string) *Updater {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	mux.HandleFunc("/latest", func(w http.ResponseWriter, _ *http.Request) {
		name := zipPrefix + version + ".zip"
		fmt.Fprintf(w, `{"tag_name":"v%s","assets":[{"name":%q,"browser_download_url":%q},{"name":%q,"browser_download_url":%q}]}`,
			version, name, server.URL+"/zip", name+".sha256.txt", server.URL+"/sum")
	})
	mux.HandleFunc("/zip", func(w http.ResponseWriter, _ *http.Request) { w.Write(archive) })
	mux.HandleFunc("/sum", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, sum+"  x.zip") })
	u := New(t.TempDir())
	u.API = server.URL + "/latest"
	return u
}

func TestDownload(t *testing.T) {
	good := bundle(t, ExeName, "README.txt")
	for name, c := range map[string]struct {
		archive []byte
		sum     string
		err     string
	}{
		"good":       {good, fmt.Sprintf("%X", sha256.Sum256(good)), ""},
		"nested":     {bundle(t, "Import_Localize/"+ExeName), "", ""},
		"traversal":  {bundle(t, "../../"+ExeName), "", ""}, // the archive's path is never used
		"tampered":   {good, strings.Repeat("0", 64), "không khớp"},
		"no sum":     {good, "none", "không chứa SHA-256"},
		"two apps":   {bundle(t, "a/"+ExeName, "b/"+ExeName), "", "nhiều"},
		"no app":     {bundle(t, "x.txt"), "", "không chứa Import_Localize.exe"},
		"not a file": {[]byte("junk"), "", "hỏng"},
	} {
		if c.sum == "" {
			c.sum = fmt.Sprintf("%x", sha256.Sum256(c.archive))
		}
		u := serve(t, "3.1.0", c.archive, c.sum)
		release, err := u.Latest(context.Background(), "", "3.0.9")
		if err != nil || !release.Newer {
			t.Fatal(release, err)
		}
		path, err := u.Download(context.Background(), release, func(int, string) {})
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err != nil || path != filepath.Join(u.Cache, "v3.1.0", ExeName) {
			t.Errorf("%s: %s %v", name, path, err)
		}
	}
}

func TestVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"3.0.1", "3.0.0", true}, {"3.10.0", "3.9.9", true}, {"3.0.0", "3.0.0", false}, {"2.9.9", "3.0.0", false}} {
		if got, err := newer(c.a, c.b); got != c.want || err != nil {
			t.Error(c, got, err)
		}
	}
	if _, err := newer("4.0.0-preview.1", "3.0.0"); err == nil {
		t.Error("không được mời cài bản thử")
	}
}

func TestReplaceKeepsAWorkingApp(t *testing.T) {
	dir := t.TempDir()
	fresh, target := filepath.Join(dir, "fresh"), filepath.Join(dir, "app.exe")
	os.WriteFile(fresh, []byte("new"), 0o755)
	os.WriteFile(target, []byte("old"), 0o755)
	if err := Replace(fresh, target); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(target); string(raw) != "new" {
		t.Error(string(raw))
	}
	Clean(target)
	os.WriteFile(fresh, []byte("newer"), 0o755)
	lock, _ := os.Open(target) // an open file cannot be renamed on Windows
	defer lock.Close()
	err := Replace(fresh, target)
	if raw, _ := os.ReadFile(target); err == nil && string(raw) != "newer" || err != nil && string(raw) != "new" {
		t.Error(err, string(raw))
	}
	if _, err := os.Stat(target + ".new"); err == nil {
		t.Error("còn file tạm")
	}
}
