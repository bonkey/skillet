package mcp

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const claudeSettings = `{
  "theme": "auto",
  "deniedMcpServers": [
    { "serverName": "by-hand" }
  ],
  "enabledPlugins": {
    "worktrunk@worktrunk": true,
    "vercel-plugin@vercel": true
  },
  "editorMode": "vim"
}
`

func settingsFile(t *testing.T, content string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), ".claude", "settings.json")
	if content != "" {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return file
}

func content(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func flip(t *testing.T, file string, want map[string]bool) []Action {
	t.Helper()
	s, err := OpenSettings(file)
	if err != nil {
		t.Fatal(err)
	}
	var actions []Action
	for _, name := range []string{"connector:Figma", "connector:Google Docs", "plugin:vercel-plugin@vercel"} {
		on, named := want[name]
		if !named {
			continue
		}
		changed, err := s.Switch(name, on)
		if err != nil {
			t.Fatal(err)
		}
		if changed {
			actions = append(actions, s.Action(name, on))
		}
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	return actions
}

func TestSwitchingOffAndOnRestoresTheFile(t *testing.T) {
	file := settingsFile(t, claudeSettings)
	off := map[string]bool{"connector:Figma": false, "connector:Google Docs": false, "plugin:vercel-plugin@vercel": false}
	actions := flip(t, file, off)
	want := strings.Replace(claudeSettings, `    { "serverName": "by-hand" }
`, `    { "serverName": "by-hand" },
    { "serverName": "claude.ai Figma" },
    { "serverName": "claude.ai Google Docs" }
`, 1)
	want = strings.Replace(want, `"vercel-plugin@vercel": true`, `"vercel-plugin@vercel": false`, 1)
	if got := content(t, file); got != want {
		t.Errorf("after switching off:\n%s\nwant:\n%s", got, want)
	}
	if len(actions) != 3 || actions[0] != (Action{OpSwitchOff, file, "connector:Figma"}) {
		t.Errorf("actions: %v", actions)
	}
	if again := flip(t, file, off); again != nil {
		t.Errorf("a switch that is already right is no action: %v", again)
	}
	flip(t, file, map[string]bool{"connector:Figma": true, "connector:Google Docs": true, "plugin:vercel-plugin@vercel": true})
	if got := content(t, file); got != claudeSettings {
		t.Errorf("after switching on again:\n%s", got)
	}
}

func TestSwitchInAFileWithoutTheKeys(t *testing.T) {
	file := settingsFile(t, "")
	flip(t, file, map[string]bool{"connector:Figma": false})
	if got, want := content(t, file), "{\n  \"deniedMcpServers\": [\n    { \"serverName\": \"claude.ai Figma\" }\n  ]\n}\n"; got != want {
		t.Errorf("a new file:\n%s\nwant:\n%s", got, want)
	}
	flip(t, file, map[string]bool{"connector:Figma": true})
	if got := content(t, file); strings.Contains(got, "Figma") {
		t.Errorf("after switching on again:\n%s", got)
	}

	untouched := settingsFile(t, "")
	flip(t, untouched, map[string]bool{"connector:Figma": true})
	if _, err := os.Stat(untouched); !os.IsNotExist(err) {
		t.Error("nothing to change must not create the file")
	}
}

func TestSettingsStates(t *testing.T) {
	file := settingsFile(t, strings.Replace(claudeSettings, `{ "serverName": "by-hand" }`,
		`{ "serverName": "by-hand" }, { "serverName": "claude.ai Figma" }, { "serverUrl": "https://x" }`, 1))
	s, err := OpenSettings(file)
	if err != nil {
		t.Fatal(err)
	}
	states, err := s.States()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"connector:Figma": false, "plugin:worktrunk@worktrunk": true, "plugin:vercel-plugin@vercel": true}
	if !reflect.DeepEqual(states, want) {
		t.Errorf("states: %v, want %v", states, want)
	}
}

func TestSettingsOfAnotherShapeAreRefused(t *testing.T) {
	file := settingsFile(t, `{"deniedMcpServers": {"a": 1}, "enabledPlugins": []}`)
	s, err := OpenSettings(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"connector:Figma", "plugin:a@b"} {
		if _, err := s.Switch(name, false); err == nil {
			t.Errorf("%s: a key of another shape must be an error", name)
		}
	}
}
