// Package sheets talks to Google Sheets with the signed-in user's own account.
package sheets

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"importlocalize/internal/config"
)

var scopes = []string{"https://www.googleapis.com/auth/spreadsheets", "https://www.googleapis.com/auth/drive.metadata.readonly"}

const scopeVersion = 1

type oauthClient struct {
	ID       string `json:"client_id"`
	Secret   string `json:"client_secret"`
	AuthURI  string `json:"auth_uri"`
	TokenURI string `json:"token_uri"`
}

// token is the file format of google-auth, shared with versions before 3.0.
type token struct {
	Access       string    `json:"token"`
	Refresh      string    `json:"refresh_token"`
	TokenURI     string    `json:"token_uri"`
	ClientID     string    `json:"client_id"`
	ClientSecret string    `json:"client_secret"`
	Scopes       []string  `json:"scopes"`
	Universe     string    `json:"universe_domain"`
	Account      string    `json:"account"`
	Expiry       time.Time `json:"expiry"`
	ScopeVersion int       `json:"import_localize_scope_version"`
}

type Auth struct {
	Dir         string
	OpenBrowser func(url string)
	HTTP        *http.Client

	mu     sync.Mutex
	cached *token
}

func NewAuth(dir string, open func(string)) *Auth {
	return &Auth{Dir: dir, OpenBrowser: open, HTTP: &http.Client{Timeout: 60 * time.Second}}
}

func (a *Auth) tokenPath() string  { return filepath.Join(a.Dir, "google_oauth_token.json") }
func (a *Auth) clientPath() string { return filepath.Join(a.Dir, "oauth_client.json") }

func readClient(path string) (*oauthClient, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("Không thể đọc OAuth Client JSON: %w", err)
	}
	var payload struct {
		Installed *oauthClient    `json:"installed"`
		Web       json.RawMessage `json:"web"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, errors.New("Không thể đọc OAuth Client JSON: file không đúng định dạng.")
	}
	c := payload.Installed
	switch {
	case c == nil && payload.Web != nil:
		return nil, errors.New("OAuth Client đang là loại Web application. Hãy tạo client loại Desktop app.")
	case c == nil:
		return nil, errors.New("File không có cấu hình 'installed'. Hãy dùng OAuth Client loại Desktop app.")
	case c.ID == "" || c.Secret == "" || c.AuthURI == "" || c.TokenURI == "":
		return nil, errors.New("OAuth Client JSON thiếu client_id, client_secret, auth_uri hoặc token_uri.")
	}
	return c, nil
}

func (a *Auth) client() (*oauthClient, error) {
	path, err := a.findClient()
	if err != nil {
		return nil, err
	}
	return readClient(path)
}

func (a *Auth) findClient() (string, error) {
	paths := []string{os.Getenv("IMPORT_LOCALIZE_OAUTH_CLIENT"), a.clientPath(),
		filepath.Join(filepath.Dir(a.Dir), "SK-Export", "oauth_client.json")}
	if exe, err := os.Executable(); err == nil {
		paths = append(paths, filepath.Join(filepath.Dir(exe), "oauth_client.json"))
	}
	for _, path := range paths {
		if info, err := os.Stat(path); path != "" && err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", errors.New("Chưa cấu hình OAuth Client. Trong Cài đặt, hãy chọn file JSON của OAuth Client loại Desktop app.")
}

// InstallClient validates and copies the client file chosen by the user.
func (a *Auth) InstallClient(source string) error {
	if _, err := readClient(source); err != nil {
		return err
	}
	data, err := os.ReadFile(source)
	if err == nil {
		err = os.MkdirAll(a.Dir, 0o755)
	}
	if err == nil {
		err = os.WriteFile(a.clientPath(), data, 0o600)
	}
	a.forget()
	return err
}

func (a *Auth) Status() (clientReady, signedIn bool) {
	_, err := a.client()
	return err == nil, a.load() != nil
}

// ClientText is the path of the OAuth client in use, or why there is none.
func (a *Auth) ClientText() string {
	path, err := a.findClient()
	if err == nil {
		_, err = readClient(path)
	}
	if err != nil {
		return err.Error()
	}
	return path
}

func (a *Auth) forget() {
	a.mu.Lock()
	a.cached = nil
	a.mu.Unlock()
}

func (a *Auth) SignOut() error {
	a.forget()
	if err := os.Remove(a.tokenPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (a *Auth) load() *token {
	data, err := os.ReadFile(a.tokenPath())
	var t token
	if err != nil || json.Unmarshal(data, &t) != nil || t.ScopeVersion != scopeVersion || t.Refresh == "" || t.TokenURI == "" {
		return nil
	}
	return &t
}

var errRevoked = errors.New("phiên đăng nhập Google đã hết hiệu lực")

// identity changes when another account signs in.
func (a *Auth) identity() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cached == nil {
		return ""
	}
	sum := sha256.Sum256([]byte(a.cached.ClientID + "|" + a.cached.Refresh))
	return string(sum[:])
}

// Token returns a valid access token, refreshing or signing in when needed.
// rejected is an access token Google has just refused, if any.
func (a *Auth) Token(ctx context.Context, rejected string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cached == nil {
		a.cached = a.load()
	}
	if t := a.cached; t != nil {
		if t.Access != "" && t.Access != rejected && time.Until(t.Expiry) > time.Minute {
			return t.Access, nil
		}
		err := a.exchange(ctx, t, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {t.Refresh}}, true)
		if err == nil {
			return t.Access, nil
		}
		if !errors.Is(err, errRevoked) {
			return "", err
		}
		a.cached = nil
		os.Remove(a.tokenPath())
	}
	t, err := a.signIn(ctx)
	if err != nil {
		return "", err
	}
	a.cached = t
	return t.Access, nil
}

func (a *Auth) exchange(ctx context.Context, t *token, form url.Values, refresh bool) error {
	form.Set("client_id", t.ClientID)
	form.Set("client_secret", t.ClientSecret)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, t.TokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := a.HTTP.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("Không kết nối được máy chủ đăng nhập Google. Kiểm tra mạng rồi thử lại.")
	}
	defer response.Body.Close()
	var body struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Expires int    `json:"expires_in"`
		Error   string `json:"error"`
	}
	json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&body)
	if refresh && body.Error == "invalid_grant" {
		return errRevoked
	}
	if response.StatusCode != http.StatusOK || body.Access == "" {
		return fmt.Errorf("Google không cấp phiên đăng nhập (HTTP %d %s).", response.StatusCode, body.Error)
	}
	t.Access, t.Expiry = body.Access, time.Now().UTC().Add(time.Duration(body.Expires)*time.Second)
	if body.Refresh != "" {
		t.Refresh = body.Refresh
	}
	return config.WriteJSON(a.tokenPath(), t)
}

func random() string {
	raw := make([]byte, 32)
	rand.Read(raw)
	return base64.RawURLEncoding.EncodeToString(raw)
}

const signInPage = `<!doctype html><html lang="vi"><meta charset="utf-8"><title>%[1]s</title>
<body style="font-family:Segoe UI,Arial;max-width:720px;margin:64px auto;padding:0 24px"><h1>%[1]s</h1>
<p>Bạn có thể đóng tab này và quay lại Import Localize.</p></body></html>`

func (a *Auth) signIn(ctx context.Context) (*token, error) {
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	state, verifier := random(), random()
	redirect := "http://" + listener.Addr().String() + "/"
	replies := make(chan url.Values, 1)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.URL.Path != "/" || query.Get("state") != state {
			http.NotFound(w, r)
			return
		}
		title := "Đăng nhập Google thành công"
		if query.Get("code") == "" {
			title = "Đăng nhập Google chưa hoàn tất"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprintf(w, signInPage, title)
		select {
		case replies <- query:
		default:
		}
	})}
	go server.Serve(listener)
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		server.Shutdown(stop)
	}()
	challenge := sha256.Sum256([]byte(verifier))
	query := url.Values{"client_id": {client.ID}, "redirect_uri": {redirect}, "response_type": {"code"},
		"scope": {strings.Join(scopes, " ")}, "state": {state}, "access_type": {"offline"},
		"include_granted_scopes": {"true"}, "prompt": {"consent select_account"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"}}
	a.OpenBrowser(client.AuthURI + "?" + query.Encode())
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(10 * time.Minute):
		return nil, errors.New("Đăng nhập Google quá thời gian chờ 10 phút.")
	case reply := <-replies:
		if reply.Get("code") == "" {
			return nil, fmt.Errorf("Google từ chối cấp quyền: %s", reply.Get("error"))
		}
		granted := strings.Fields(reply.Get("scope"))
		for _, scope := range scopes {
			if len(granted) > 0 && !contains(granted, scope) {
				return nil, errors.New("Bạn chưa cho phép đủ quyền. Đăng nhập lại và chọn cả quyền Google Sheets và xem thông tin file Drive.")
			}
		}
		t := &token{TokenURI: client.TokenURI, ClientID: client.ID, ClientSecret: client.Secret, Scopes: scopes,
			Universe: "googleapis.com", ScopeVersion: scopeVersion}
		return t, a.exchange(ctx, t, url.Values{"grant_type": {"authorization_code"}, "code": {reply.Get("code")},
			"redirect_uri": {redirect}, "code_verifier": {verifier}}, false)
	}
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
