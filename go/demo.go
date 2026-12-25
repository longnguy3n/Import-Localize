//go:build demo

// The demo serves the real page and services in a browser, with an in-memory
// spreadsheet: go run -tags demo . <port> <folder with locale assets> [mapping.json]
package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"importlocalize/internal/config"
	"importlocalize/internal/locale"
	"importlocalize/internal/sheets"
)

//go:embed frontend
var frontend embed.FS

type browser struct {
	mu     sync.Mutex
	events []any
}

func (b *browser) Emit(event string, data any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, []any{event, data})
}
func (b *browser) PickFolder(string, string) (string, error) { return os.Args[2], nil }
func (b *browser) PickFile(string, string) (string, error)   { return os.Args[len(os.Args)-1], nil }
func (b *browser) OpenURL(link string) {
	b.Emit("log", map[string]string{"level": "info", "text": "Mở " + link})
}
func (b *browser) Quit() {}

const bridge = `
window.go = {main: {App: new Proxy({}, {get: (_, name) => async (...args) => {
  const reply = await (await fetch('/call/' + name, {method: 'POST', body: JSON.stringify(args)})).json();
  if (reply.error) throw reply.error;
  return reply.value;
}})}};
const handlers = {};
window.runtime = {EventsOn: (name, f) => handlers[name] = f, ClipboardSetText: t => navigator.clipboard.writeText(t)};
setInterval(async () => { for (const [name, data] of await (await fetch('/events')).json()) handlers[name]?.(data); }, 120);
`

func main() {
	dir, err := os.MkdirTemp("", "import-localize-demo-")
	if err != nil {
		panic(err)
	}
	fake := sheets.NewFake()
	fake.Fail = func(string) sheets.Failure { time.Sleep(150 * time.Millisecond); return sheets.None }
	server := httptest.NewServer(fake)
	paths, _ := locale.ScanFolder(os.Args[2])
	for i, path := range paths {
		asset, err := locale.ReadAsset(path)
		if err != nil {
			panic(err)
		}
		rows := asset.Rows()
		for n := 1 + i; n < len(rows); n += 97 {
			rows[n][3] += " (bản cũ)"
		}
		for _, role := range []string{"upload_", "export_"} {
			fake.Add(role+asset.Languages[0].Code, len(rows)+20, 6, rows)
		}
	}
	host := &browser{}
	settings := config.Load("")
	settings.SheetURL, settings.UnityFolder = "https://docs.google.com/spreadsheets/d/book/edit", os.Args[2]
	if len(os.Args) > 3 {
		settings.MappingPath = os.Args[3]
	}
	config.Save(filepath.Join(dir, "config.json"), settings)
	app := NewApp(dir, host)
	app.client = sheets.NewFakeClient(dir, server.URL)

	pages, _ := fs.Sub(frontend, "frontend")
	files := http.FileServer(http.FS(pages))
	http.Handle("/", files)
	http.HandleFunc("/wails/runtime.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Write([]byte(bridge))
	})
	http.HandleFunc("/wails/ipc.js", func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Type", "text/javascript") })
	http.HandleFunc("/events", func(w http.ResponseWriter, _ *http.Request) {
		host.mu.Lock()
		defer host.mu.Unlock()
		json.NewEncoder(w).Encode(append([]any{}, host.events...))
		host.events = nil
	})
	http.HandleFunc("/call/{name}", func(w http.ResponseWriter, r *http.Request) {
		method := reflect.ValueOf(app).MethodByName(r.PathValue("name"))
		var raw []json.RawMessage
		json.NewDecoder(r.Body).Decode(&raw)
		args := make([]reflect.Value, method.Type().NumIn())
		for i := range args {
			value := reflect.New(method.Type().In(i))
			if i < len(raw) {
				json.Unmarshal(raw[i], value.Interface())
			}
			args[i] = value.Elem()
		}
		reply := map[string]any{}
		for _, out := range method.Call(args) {
			if err, failed := out.Interface().(error); failed {
				reply["error"] = err.Error()
			} else if out.Type() != reflect.TypeFor[error]() {
				reply["value"] = out.Interface()
			}
		}
		json.NewEncoder(w).Encode(reply)
	})
	fmt.Println("http://127.0.0.1:" + os.Args[1])
	panic(http.ListenAndServe("127.0.0.1:"+os.Args[1], nil))
}
