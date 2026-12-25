package sheets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	attempts     = 6
	readTimeout  = 120 * time.Second
	writeTimeout = 195 * time.Second // Sheets may work on one request for 180 seconds
)

type Logger func(message string)

func (l Logger) printf(format string, args ...any) {
	if l != nil {
		l(fmt.Sprintf(format, args...))
	}
}

// Client reuses one connection pool for every request.
type Client struct {
	Auth      *Auth
	HTTP      *http.Client
	SheetsURL string
	DriveURL  string
	Wait      func(ctx context.Context, d time.Duration) error // replaced in tests

	mu      sync.Mutex
	editors map[string]bool // spreadsheets this account may edit, checked once per session
}

func NewClient(auth *Auth) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = readers
	return &Client{Auth: auth, HTTP: &http.Client{Transport: transport},
		SheetsURL: "https://sheets.googleapis.com/v4/spreadsheets/", DriveURL: "https://www.googleapis.com/drive/v3/files/",
		Wait: wait, editors: map[string]bool{}}
}

func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

type apiError struct {
	status  int
	message string
	delay   time.Duration
}

func (e *apiError) Error() string { return e.message }

// transient failures may or may not have been applied by the server.
func transient(err error) bool {
	var api *apiError
	if errors.As(err, &api) {
		switch api.status {
		case 0, 408, 429, 500, 502, 503, 504:
			return true
		}
	}
	return false
}

func describe(action string, response *http.Response, body []byte) error {
	var payload struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	json.Unmarshal(body, &payload)
	detail := payload.Error.Message
	if detail == "" {
		detail = response.Status
	}
	err := &apiError{status: response.StatusCode, message: fmt.Sprintf("%s thất bại: %s", action, detail)}
	switch {
	case response.StatusCode == 403 && strings.Contains(strings.ToLower(detail), "drive api"):
		err.message = "Google Drive API chưa được bật cho OAuth Project."
	case response.StatusCode == 403 && !strings.Contains(strings.ToLower(detail), "quota"):
		err.message = "Tài khoản Google hiện tại không có quyền Editor với bảng tính này."
	case response.StatusCode == 404:
		err.message = "Không tìm thấy bảng tính, hoặc tài khoản hiện tại không có quyền truy cập."
	case response.StatusCode == 429:
		err.message = "Google Sheets API đang giới hạn tần suất. Hãy thử lại sau ít phút."
	}
	if raw := response.Header.Get("Retry-After"); raw != "" {
		if seconds, bad := strconv.Atoi(raw); bad == nil {
			err.delay = time.Duration(seconds) * time.Second
		} else if at, bad := http.ParseTime(raw); bad == nil {
			err.delay = time.Until(at)
		}
	}
	return err
}

// once sends a single request and refreshes the sign-in if Google rejects it.
func (c *Client) once(ctx context.Context, method, target, action string, body []byte, out any) error {
	rejected := ""
	for {
		access, err := c.Auth.Token(ctx, rejected)
		if err != nil {
			return err
		}
		request, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+access)
		if body != nil {
			request.Header.Set("Content-Type", "application/json; charset=utf-8")
		}
		response, err := c.HTTP.Do(request)
		var data []byte
		if err == nil {
			data, err = io.ReadAll(response.Body)
			response.Body.Close()
		}
		if err != nil {
			var cause *url.Error
			if errors.As(err, &cause) {
				err = cause.Err
			}
			return &apiError{message: fmt.Sprintf("%s: mất kết nối tới Google (%v).", action, err)}
		}
		if response.StatusCode == http.StatusUnauthorized && rejected == "" {
			rejected = access
			continue
		}
		if response.StatusCode >= 400 {
			return describe(action, response, data)
		}
		if out != nil {
			if err := json.Unmarshal(data, out); err != nil {
				return &apiError{message: action + ": Google trả về dữ liệu không đầy đủ."}
			}
		}
		return nil
	}
}

func backoff(attempt int, err error) time.Duration {
	var api *apiError
	errors.As(err, &api)
	switch {
	case api.delay > 0:
		return min(api.delay, 2*time.Minute)
	case api.status == 429:
		return min(64*time.Second, time.Second<<(attempt+1)) + time.Duration(rand.Int64N(int64(time.Second)))
	}
	return min(8*time.Second, 400*time.Millisecond<<(attempt-1))
}

// call retries requests that are safe to repeat: every read, and writes of fixed
// values to fixed cells. A write already sent is allowed to finish after Stop.
func (c *Client) call(ctx context.Context, method, target, action string, body []byte, out any, write bool, log Logger) error {
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := c.attempt(ctx, method, target, action, body, out, write)
		if cancelled := ctx.Err(); cancelled != nil {
			return cancelled
		}
		if err == nil || !transient(err) || attempt == attempts {
			return err
		}
		delay := backoff(attempt, err)
		log.printf("%v Thử lại %d/%d sau %.1f giây.", err, attempt+1, attempts, delay.Seconds())
		if err := c.Wait(ctx, delay); err != nil {
			return err
		}
	}
}

func (c *Client) attempt(ctx context.Context, method, target, action string, body []byte, out any, write bool) error {
	limit := readTimeout
	if write {
		ctx, limit = context.WithoutCancel(ctx), writeTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return c.once(ctx, method, target, action, body, out)
}

var (
	docsPath  = regexp.MustCompile(`^/spreadsheets/(?:u/\d+/)?d/([\w-]+)(?:/.*)?$`)
	drivePath = regexp.MustCompile(`^/file/d/([\w-]+)(?:/.*)?$`)
	plainID   = regexp.MustCompile(`^[\w-]+$`)
)

// SpreadsheetID accepts the usual Google Sheets and Drive share links.
func SpreadsheetID(link string) (string, error) {
	invalid := errors.New("Link Google Sheet không hợp lệ.")
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" && u.Port() != "443" {
		return "", invalid
	}
	var match []string
	switch strings.ToLower(u.Hostname()) {
	case "docs.google.com":
		match = docsPath.FindStringSubmatch(u.Path)
	case "drive.google.com":
		if strings.TrimRight(u.Path, "/") == "/open" {
			if ids := u.Query()["id"]; len(ids) == 1 && plainID.MatchString(ids[0]) {
				return ids[0], nil
			}
			return "", invalid
		}
		match = drivePath.FindStringSubmatch(u.Path)
	}
	if match == nil {
		return "", invalid
	}
	return match[1], nil
}

type Tab struct {
	ID      int    `json:"sheetId"`
	Title   string `json:"title"`
	Type    string `json:"sheetType"`
	Rows    int    `json:"-"`
	Columns int    `json:"-"`
	Frozen  int    `json:"-"`
	Grid    struct {
		Rows    int `json:"rowCount"`
		Columns int `json:"columnCount"`
		Frozen  int `json:"frozenRowCount"`
	} `json:"gridProperties"`
}

// Book is a spreadsheet's name and tab list, read in one request.
type Book struct {
	ID, Title string
	Tabs      []Tab
}

func (c *Client) metadata(ctx context.Context, id string, log Logger) (*Book, error) {
	var body struct {
		Properties struct {
			Title string `json:"title"`
		} `json:"properties"`
		Sheets []struct {
			Properties Tab `json:"properties"`
		} `json:"sheets"`
	}
	target := c.SheetsURL + id + "?fields=" + url.QueryEscape("properties/title,sheets(properties(sheetId,title,sheetType,gridProperties(rowCount,columnCount,frozenRowCount)))")
	if err := c.call(ctx, http.MethodGet, target, "Đọc danh sách tab", nil, &body, false, log); err != nil {
		var api *apiError
		if errors.As(err, &api) && api.status == 400 {
			return nil, errors.New("Không đọc được bảng tính. Hãy kiểm tra link Drive có trỏ đến Google Sheets.")
		}
		return nil, err
	}
	book := &Book{ID: id, Title: body.Properties.Title}
	for _, sheet := range body.Sheets {
		tab := sheet.Properties
		tab.Rows, tab.Columns, tab.Frozen = tab.Grid.Rows, tab.Grid.Columns, tab.Grid.Frozen
		book.Tabs = append(book.Tabs, tab)
	}
	return book, nil
}

func (c *Client) checkEditor(ctx context.Context, id string, log Logger) error {
	var file struct {
		MimeType     string `json:"mimeType"`
		Trashed      bool   `json:"trashed"`
		Capabilities struct {
			CanEdit bool `json:"canEdit"`
		} `json:"capabilities"`
	}
	target := c.DriveURL + id + "?supportsAllDrives=true&fields=" + url.QueryEscape("mimeType,trashed,capabilities(canEdit)")
	if err := c.call(ctx, http.MethodGet, target, "Kiểm tra quyền Editor", nil, &file, false, log); err != nil {
		return err
	}
	switch {
	case file.Trashed:
		return errors.New("Google Sheet đang nằm trong Thùng rác.")
	case file.MimeType != "application/vnd.google-apps.spreadsheet":
		return errors.New("Link Drive cần trỏ tới một bảng tính Google Sheets.")
	case !file.Capabilities.CanEdit:
		return errors.New("Tài khoản đang đăng nhập chỉ có quyền xem. Hãy cấp quyền Editor hoặc đổi tài khoản.")
	}
	return nil
}

// Open reads the tab list and, once per session, checks that the account may edit.
func (c *Client) Open(ctx context.Context, link string, log Logger) (*Book, error) {
	id, err := SpreadsheetID(link)
	if err != nil {
		return nil, err
	}
	// Sign in before starting parallel requests.
	if _, err := c.Auth.Token(ctx, ""); err != nil {
		return nil, err
	}
	key := c.Auth.identity() + "|" + id
	c.mu.Lock()
	known := c.editors[key]
	c.mu.Unlock()
	if known {
		return c.metadata(ctx, id, log)
	}
	permission := make(chan error, 1)
	go func() { permission <- c.checkEditor(ctx, id, log) }()
	book, err := c.metadata(ctx, id, log)
	if denied := <-permission; denied != nil {
		return nil, denied
	}
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.editors[key] = true
	c.mu.Unlock()
	return book, nil
}

// Title reads only the spreadsheet name, without starting a sign-in.
func (c *Client) Title(ctx context.Context, link string) (string, error) {
	id, err := SpreadsheetID(link)
	if err != nil {
		return "", err
	}
	if _, signedIn := c.Auth.Status(); !signedIn {
		return "", errors.New("Đăng nhập Google để xem tên bảng tính.")
	}
	var body struct {
		Properties struct {
			Title string `json:"title"`
		} `json:"properties"`
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err = c.once(ctx, http.MethodGet, c.SheetsURL+id+"?fields=properties%2Ftitle", "Đọc tên bảng tính", nil, &body)
	return body.Properties.Title, err
}
