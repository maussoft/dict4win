// Package config keeps the settings of dict4win in
// %APPDATA%\dict4win\settings.json.
package config

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Settings is everything that is remembered between runs.
type Settings struct {
	// Engine is the ID of the speech engine.
	Engine string `json:"engine"`
	// Language is the code of the language to recognize; empty until the
	// first start, which takes the language of Windows.
	Language string `json:"language"`
	// NotesFolder is where meeting notes go; empty is the folder "Meeting
	// notes" in the Documents of the user.
	NotesFolder string `json:"notesFolder"`
	// LowCPU asks the engine to do less work, for slower computers.
	LowCPU bool `json:"lowCpu"`
	// PressToType types what you say after PressKey is pressed, until it
	// is pressed again, which ends it with Enter.
	PressToType bool   `json:"pressToType"`
	PressKey    string `json:"pressKey"` // empty is the default key
}

// Default returns the settings of a first run.
func Default() *Settings { return &Settings{Engine: "tinyasr"} }

// Dir returns the folder of the settings file.
func Dir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "dict4win"), nil
}

// Load reads the settings; without a readable file it returns the defaults.
// First reports that there is no settings file yet.
func Load(dir string) (s *Settings, first bool) {
	s = Default()
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		return s, os.IsNotExist(err)
	}
	if json.Unmarshal(data, s) != nil {
		return Default(), false
	}
	if s.Engine == "" {
		s.Engine = Default().Engine
	}
	return s, false
}

// Save writes the settings.
func (s *Settings) Save(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "settings.json.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "settings.json"))
}
