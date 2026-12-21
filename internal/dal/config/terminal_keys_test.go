package config_test

import (
	"maps"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func requireKeysError(t *testing.T, err error, tokens ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("LoadTerminalKeys returned nil error, want refusal mentioning %v", tokens)
	}
	for _, token := range tokens {
		if !strings.Contains(err.Error(), token) {
			t.Fatalf("LoadTerminalKeys error = %q, want mention of %q", err.Error(), token)
		}
	}
}

func requireLoadedKeys(t *testing.T, got, want map[string]string) {
	t.Helper()
	if !maps.Equal(got, want) {
		t.Fatalf("loaded keys = %v, want %v", got, want)
	}
}

func TestLoadTerminalKeysSettingsOverridesConfigPerID(t *testing.T) {
	home := t.TempDir()
	writeConfigFile(t, home, "config.toml", `[keys]
cycle_mode = "Ctrl+X"
queue_followup = "Alt+K"
review = "Ctrl+B"
history = "F2"
editor = "Alt+G"
recall_queued = "Alt+Down"
machines = "Alt+M"
`)
	writeConfigFile(t, home, "settings.toml", `[keys]
review = "F3"
machines = "Ctrl+S"
`)
	got, err := config.LoadTerminalKeys(home)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"cycle_mode":     "Ctrl+X",
		"queue_followup": "Alt+K",
		"review":         "F3",
		"history":        "F2",
		"editor":         "Alt+G",
		"recall_queued":  "Alt+Down",
		"machines":       "Ctrl+S",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("merged keys = %v, want %v", got, want)
	}
}

func TestLoadTerminalKeysEachIDSettingsWinsOverConfig(t *testing.T) {
	tests := []struct {
		id            string
		configValue   string
		settingsValue string
	}{
		{id: "cycle_mode", configValue: "Ctrl+X", settingsValue: "Ctrl+B"},
		{id: "queue_followup", configValue: "Alt+K", settingsValue: "Alt+L"},
		{id: "review", configValue: "Ctrl+S", settingsValue: "F2"},
		{id: "history", configValue: "Ctrl+L", settingsValue: "Alt+R"},
		{id: "editor", configValue: "Alt+G", settingsValue: "F4"},
		{id: "recall_queued", configValue: "Alt+Down", settingsValue: "Alt+Up"},
		{id: "machines", configValue: "Alt+M", settingsValue: "Ctrl+G"},
	}
	for _, tc := range tests {
		t.Run(tc.id, func(t *testing.T) {
			home := t.TempDir()
			writeConfigFile(t, home, "config.toml", "[keys]\n"+tc.id+" = \""+tc.configValue+"\"\n")
			writeConfigFile(t, home, "settings.toml", "[keys]\n"+tc.id+" = \""+tc.settingsValue+"\"\n")
			got, err := config.LoadTerminalKeys(home)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{tc.id: tc.settingsValue}
			if !maps.Equal(got, want) {
				t.Fatalf("merged keys = %v, want only %v", got, want)
			}
		})
	}
}

func TestLoadTerminalKeysEmptyAbsentAndSingleLayer(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  map[string]string
	}{
		{
			name: "absent files",
			want: map[string]string{},
		},
		{
			name: "empty files",
			files: map[string]string{
				"config.toml":   "",
				"settings.toml": "",
			},
			want: map[string]string{},
		},
		{
			name: "config only",
			files: map[string]string{
				"config.toml": "[keys]\nreview = \"Ctrl+X\"\n",
			},
			want: map[string]string{"review": "Ctrl+X"},
		},
		{
			name: "settings only",
			files: map[string]string{
				"settings.toml": "[keys]\nhistory = \"F5\"\n",
			},
			want: map[string]string{"history": "F5"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			for name, content := range tc.files {
				writeConfigFile(t, home, name, content)
			}
			got, err := config.LoadTerminalKeys(home)
			if err != nil {
				t.Fatal(err)
			}
			requireLoadedKeys(t, got, tc.want)
		})
	}
	t.Run("empty home ignores working directory files", func(t *testing.T) {
		cwd := t.TempDir()
		t.Chdir(cwd)
		configKey := "sentinel_config_key"
		settingsKey := "sentinel_settings_key"
		writeConfigFile(t, cwd, "config.toml", "[keys]\n"+configKey+" = \"F9\"\n")
		writeConfigFile(t, cwd, "settings.toml", "[keys]\n"+settingsKey+" = \"F10\"\n")
		got, err := config.LoadTerminalKeys("")
		if err != nil {
			t.Fatal(err)
		}
		requireLoadedKeys(t, got, map[string]string{})
	})
}

func TestLoadTerminalKeysRejectsWrongTypeAndMalformedLayer(t *testing.T) {
	tests := []struct {
		name     string
		config   string
		settings string
		tokens   []string
	}{
		{
			name:   "config wrong type",
			config: "[keys]\nreview = 42\n",
			tokens: []string{"config.toml", "cannot decode", "review"},
		},
		{
			name:     "settings wrong type",
			settings: "[keys]\nhistory = true\n",
			tokens:   []string{"settings.toml", "cannot decode", "history"},
		},
		{
			name:   "config malformed",
			config: "[keys\nreview = \"Ctrl+X\"\n",
			tokens: []string{"config.toml"},
		},
		{
			name:     "settings malformed despite valid config",
			config:   "[keys]\nreview = \"Ctrl+X\"\n",
			settings: "[keys]\nhistory = \n",
			tokens:   []string{"settings.toml"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if tc.config != "" {
				writeConfigFile(t, home, "config.toml", tc.config)
			}
			if tc.settings != "" {
				writeConfigFile(t, home, "settings.toml", tc.settings)
			}
			_, err := config.LoadTerminalKeys(home)
			requireKeysError(t, err, tc.tokens...)
		})
	}
}

func TestLoadTerminalKeysRejectsUnknownTopLevelKey(t *testing.T) {
	home := t.TempDir()
	writeConfigFile(t, home, "config.toml", "bogus_top = 1\n[keys]\nreview = \"Ctrl+X\"\n")
	_, err := config.LoadTerminalKeys(home)
	requireKeysError(t, err, "bogus_top")
}
