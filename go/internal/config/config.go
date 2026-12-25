// Package config stores per-user settings in the same files as versions before 3.0.
package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Version is replaced by tests of the updater.
var Version = "3.1.0"

// Dir is %APPDATA%\Import Localize.
func Dir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	return filepath.Join(base, "Import Localize")
}

func File(name string) string { return filepath.Join(Dir(), name) }

type Settings struct {
	SheetURL         string `json:"sheet_url"`
	ValueInputOption string `json:"value_input_option"`
	UnityFolder      string `json:"unity_folder"`
	MappingPath      string `json:"mapping_path"`
	FixFile          string `json:"fix_file"`
	Direction        string `json:"direct_direction"`
	WindowWidth      int    `json:"window_width"`
	WindowHeight     int    `json:"window_height"`
	AutoCheckUpdates bool   `json:"auto_check_updates"`
	UpdateRepository string `json:"update_repository"`
	LogExpanded      bool   `json:"ui_log_expanded"`
}

func defaults() Settings {
	return Settings{ValueInputOption: "RAW", Direction: "upload", WindowWidth: 900, WindowHeight: 860, AutoCheckUpdates: true}
}

func readRaw(path string) map[string]json.RawMessage {
	raw := map[string]json.RawMessage{}
	if data, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(data, &raw) != nil || raw == nil {
			raw = map[string]json.RawMessage{}
		}
	}
	return raw
}

// Load falls back to a default for every value that is missing or malformed.
func Load(path string) Settings {
	raw, s := readRaw(path), defaults()
	text := func(key string, target *string) {
		var value string
		if json.Unmarshal(raw[key], &value) == nil && value != "" && !strings.Contains(value, "\x00") {
			*target = value
		}
	}
	size := func(key string, target *int, least int) {
		var value int
		if json.Unmarshal(raw[key], &value) == nil && value >= least && value <= 10000 {
			*target = value
		}
	}
	text("sheet_url", &s.SheetURL)
	text("value_input_option", &s.ValueInputOption)
	text("unity_folder", &s.UnityFolder)
	text("mapping_path", &s.MappingPath)
	text("fix_file", &s.FixFile)
	text("direct_direction", &s.Direction)
	size("window_width", &s.WindowWidth, 700)
	size("window_height", &s.WindowHeight, 600)
	if value, ok := raw["auto_check_updates"]; ok && string(value) == "false" {
		s.AutoCheckUpdates = false
	}
	text("update_repository", &s.UpdateRepository)
	s.LogExpanded = string(raw["ui_log_expanded"]) == "true"
	if s.ValueInputOption != "USER_ENTERED" {
		s.ValueInputOption = "RAW"
	}
	if s.Direction != "download" {
		s.Direction = "upload"
	}
	if s.MappingPath == "" { // before 2.0 mapping.json was found through the CSV folder
		var folder string
		text("upload_folder", &folder)
		s.MappingPath = mappingIn(folder)
	}
	return s
}

func mappingIn(folder string) string {
	if folder != "" {
		path := filepath.Join(folder, "data", "mapping.json")
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

// Mapping is the chosen mapping.json, or data/mapping.json inside the Unity folder.
func (s Settings) Mapping() string {
	if s.MappingPath != "" {
		return s.MappingPath
	}
	return mappingIn(s.UnityFolder)
}

// Save keeps keys this version does not know, so older versions can share the file.
func Save(path string, s Settings) error {
	raw := readRaw(path)
	data, err := json.Marshal(s)
	if err == nil {
		err = json.Unmarshal(data, &raw)
	}
	if err != nil {
		return err
	}
	return WriteJSON(path, raw)
}

// WriteJSON replaces a private file atomically.
func WriteJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
