//go:build !demo

// Import Localize copies translations between Unity locale assets and Google Sheets.
package main

import (
	"context"
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"importlocalize/internal/config"
	"importlocalize/internal/update"
)

//go:embed frontend
var frontend embed.FS

type window struct{ ctx context.Context }

func (w *window) Emit(event string, data any) { runtime.EventsEmit(w.ctx, event, data) }
func (w *window) OpenURL(link string)         { runtime.BrowserOpenURL(w.ctx, link) }
func (w *window) Quit()                       { runtime.Quit(w.ctx) }

func (w *window) PickFolder(title, start string) (string, error) {
	if info, err := os.Stat(start); err != nil || !info.IsDir() {
		start = ""
	}
	return runtime.OpenDirectoryDialog(w.ctx, runtime.OpenDialogOptions{Title: title, DefaultDirectory: filepath.Clean(start)})
}

func (w *window) PickFile(title, pattern string) (string, error) {
	return runtime.OpenFileDialog(w.ctx, runtime.OpenDialogOptions{Title: title, Filters: []runtime.FileFilter{{DisplayName: pattern, Pattern: pattern}}})
}

func main() {
	exe, _ := os.Executable()
	if len(os.Args) == 2 && os.Args[1] == "--self-test" {
		os.Exit(selfTest())
	}
	if len(os.Args) == 3 && os.Args[1] == update.InstallFlag {
		os.Exit(update.RunHelper(exe, os.Args[2]))
	}
	go func() { // the version that installed this one may still be closing
		for range 20 {
			update.Clean(exe)
			time.Sleep(500 * time.Millisecond)
		}
	}()
	w := &window{}
	app := NewApp(config.Dir(), w)
	pages, _ := fs.Sub(frontend, "frontend")
	err := wails.Run(&options.App{
		Title: "Import Localize v" + config.Version, Width: app.settings.WindowWidth, Height: app.settings.WindowHeight, MinWidth: 700, MinHeight: 600,
		AssetServer:      &assetserver.Options{Assets: pages},
		BackgroundColour: options.NewRGB(245, 245, 245),
		Bind:             []any{app},
		OnStartup:        func(ctx context.Context) { w.ctx = ctx },
		OnBeforeClose: func(ctx context.Context) bool {
			if app.Busy() {
				runtime.MessageDialog(ctx, runtime.MessageDialogOptions{Type: runtime.InfoDialog, Title: "Import Localize v" + config.Version,
					Message: "Đang có tác vụ chạy. Bấm Dừng và chờ hoàn tất trước khi đóng ứng dụng."})
				return true
			}
			if !runtime.WindowIsMaximised(ctx) {
				width, height := runtime.WindowGetSize(ctx)
				app.settings.WindowWidth, app.settings.WindowHeight = width, height
				config.Save(filepath.Join(app.dir, "config.json"), app.settings)
			}
			return false
		},
		Windows: &windows.Options{Theme: windows.Light, WebviewUserDataPath: filepath.Join(app.dir, "webview")},
	})
	if err != nil {
		println(err.Error())
		os.Exit(1)
	}
}
