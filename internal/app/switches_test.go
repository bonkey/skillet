package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bonkey/skillet/internal/mcp"
	"github.com/bonkey/skillet/internal/session"
)

const (
	figma  = "connector:Figma"
	notion = "connector:Notion"
	vercel = "plugin:vercel-plugin@vercel"
)

// withSettings gives the home directory the settings of Claude Code, with one
// plugin installed, and the overlay a disabled list.
func withSettings(t *testing.T, e *env, disabled ...string) (settings string) {
	t.Helper()
	e.add(t, false)
	settings = filepath.Join(e.p.Home, ".claude", "settings.json")
	write(t, settings, "{\n  \"enabledPlugins\": {\n    \"vercel-plugin@vercel\": true\n  }\n}\n")
	relist(t, e, disabled...)
	return settings
}

// relist stands for the user editing the disabled list of config.local.toml.
func relist(t *testing.T, e *env, disabled ...string) {
	t.Helper()
	write(t, e.p.LocalConfigFile(), "disabled = ['"+strings.Join(disabled, "', '")+"']\n")
	if len(disabled) == 0 {
		write(t, e.p.LocalConfigFile(), "disabled = []\n")
	}
	a, err := OpenWith(e.p, e.app.Gists)
	if err != nil {
		t.Fatal(err)
	}
	e.app = a
}

func states(t *testing.T, file string) map[string]bool {
	t.Helper()
	s, err := mcp.OpenSettings(file)
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.States()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func expect(t *testing.T, when, file string, want map[string]bool) {
	t.Helper()
	if got := states(t, file); !reflect.DeepEqual(got, want) {
		t.Errorf("%s: %v, want %v", when, got, want)
	}
}

func syncAll(t *testing.T, e env) SyncReport {
	t.Helper()
	report, err := e.app.Sync(e.app.Global(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func TestSyncAppliesTheDisabledListToConnectorsAndPlugins(t *testing.T) {
	e := setup(t)
	settings := withSettings(t, &e, figma, vercel)
	before := read(t, settings)

	dry, err := e.app.Sync(e.app.Global(), SyncOptions{DryRun: true})
	if err != nil || len(dry.Switches) != 2 || read(t, settings) != before {
		t.Fatalf("a dry run reports and writes nothing: %+v %v", dry.Switches, err)
	}
	if report := syncAll(t, e); len(report.Switches) != 2 {
		t.Errorf("report: %+v", report.Switches)
	}
	expect(t, "listed", settings, map[string]bool{figma: false, vercel: false})
	if report := syncAll(t, e); len(report.Switches) != 0 {
		t.Errorf("a second sync changes nothing: %+v", report.Switches)
	}

	relist(t, &e)
	syncAll(t, e)
	expect(t, "no longer listed", settings, map[string]bool{vercel: true})
	if read(t, settings) != before {
		t.Errorf("the file is as it was before:\n%s", read(t, settings))
	}
}

func TestSyncLeavesSwitchesOfTheUserAlone(t *testing.T) {
	e := setup(t)
	settings := withSettings(t, &e, figma)
	write(t, settings, `{"deniedMcpServers": [{"serverName": "claude.ai Notion"}], "enabledPlugins": {"a@b": false}}`)
	syncAll(t, e)
	relist(t, &e)
	syncAll(t, e)
	expect(t, "set by hand, never listed", settings, map[string]bool{notion: false, "plugin:a@b": false})
}

func TestSyncWithoutSwitchesCreatesNoSettings(t *testing.T) {
	e := setup(t)
	e.add(t, false)
	syncAll(t, e)
	if _, err := os.Stat(filepath.Join(e.p.Home, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Error("no settings file without a switch to write")
	}
}

func TestSyncOfOtherAgentsLeavesClaudeCodeAlone(t *testing.T) {
	e := setup(t)
	settings := withSettings(t, &e, figma)
	e.app.UseAgents([]string{"codex"})
	syncAll(t, e)
	expect(t, "claude-code is not among the agents", settings, map[string]bool{vercel: true})
	if _, err := e.app.Toggle(e.app.Global(), false, false, figma); err == nil || !strings.Contains(err.Error(), "claude-code") {
		t.Errorf("naming a switch without claude-code is an error: %v", err)
	}
}

func TestAPluginThatIsNotInstalled(t *testing.T) {
	e := setup(t)
	settings := withSettings(t, &e, "plugin:gone@market")
	report := syncAll(t, e)
	if len(report.Notes) != 1 || !strings.Contains(report.Notes[0], "plugin:gone@market") {
		t.Errorf("sync notes it: %v", report.Notes)
	}
	if _, err := e.app.Toggle(e.app.Global(), false, false, figma, "plugin:gone@market"); err == nil {
		t.Error("naming it in a command is an error")
	}
	expect(t, "nothing is written", settings, map[string]bool{vercel: true})
}

func TestToggleSwitches(t *testing.T) {
	e := setup(t)
	settings := withSettings(t, &e, notion)
	syncAll(t, e)

	report, err := e.app.Toggle(e.app.Global(), false, false, figma, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Switches) != 1 || len(report.Notes) != 1 || !strings.Contains(report.Notes[0], figma) || !strings.Contains(report.Notes[0], "switches it on again") {
		t.Errorf("off, though not listed: %+v %v", report.Switches, report.Notes)
	}
	report, err = e.app.Toggle(e.app.Global(), true, false, notion)
	if err != nil || len(report.Notes) != 1 || !strings.Contains(report.Notes[0], "switches it off again") {
		t.Errorf("on, though listed as off: %v %v", report.Notes, err)
	}
	expect(t, "after the commands", settings, map[string]bool{figma: false, vercel: true})
	syncAll(t, e)
	expect(t, "the next sync follows the list", settings, map[string]bool{notion: false, vercel: true})

	if _, err := e.app.Toggle(e.app.Global(), false, true, figma); err == nil || !strings.Contains(err.Error(), "config.local.toml") {
		t.Errorf("--save has no entry to flag: %v", err)
	}
	if _, err := e.app.Toggle(e.app.Global(), false, false, "plugin:vercel-plugin"); err == nil {
		t.Error("a plugin needs its marketplace")
	}
}

func TestPluginsInAProject(t *testing.T) {
	e := setup(t)
	settings := withSettings(t, &e, vercel)
	syncAll(t, e)
	project, err := e.app.ProjectScope()
	if err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(project.Root, ".claude", "settings.local.json")
	toggle := func(on bool, name string) error {
		_, err := e.app.Toggle(project, on, false, name)
		return err
	}

	if err := toggle(true, vercel); err != nil {
		t.Fatal(err)
	}
	expect(t, "on in the project", local, map[string]bool{vercel: true})
	expect(t, "and still off elsewhere", settings, map[string]bool{vercel: false})
	if err := toggle(false, vercel); err != nil {
		t.Fatal(err)
	}
	expect(t, "off again follows the global switch", local, map[string]bool{})

	relist(t, &e)
	syncAll(t, e)
	if err := toggle(false, vercel); err != nil {
		t.Fatal(err)
	}
	expect(t, "off in the project only", local, map[string]bool{vercel: false})
	expect(t, "and on elsewhere", settings, map[string]bool{vercel: true})

	if err := toggle(true, figma); err == nil || !strings.Contains(err.Error(), "skillet run") {
		t.Errorf("a project cannot switch a connector: %v", err)
	}
}

func TestRunSwitchesOnWhileTheCommandRuns(t *testing.T) {
	e := setup(t)
	settings := withSettings(t, &e, figma, vercel)
	syncAll(t, e)
	if _, err := e.app.Toggle(e.app.Global(), false, false, notion); err != nil {
		t.Fatal(err)
	}
	seen := filepath.Join(t.TempDir(), "seen.json")
	code, err := e.app.Run([]string{figma, notion}, []string{"cp", settings, seen})
	if err != nil || code != 0 {
		t.Fatalf("run: %d %v", code, err)
	}
	expect(t, "while it runs", seen, map[string]bool{vercel: false})
	expect(t, "afterwards", settings, map[string]bool{figma: false, notion: false, vercel: false})
}

func TestSyncKeepsTheSwitchesOfARunningSession(t *testing.T) {
	e := setup(t)
	settings := withSettings(t, &e, figma)
	syncAll(t, e)
	if err := session.Write(e.p.SessionsDir(), os.Getpid(), session.Session{Switches: []string{figma}}); err != nil {
		t.Fatal(err)
	}
	syncAll(t, e)
	expect(t, "a session holds it on", settings, map[string]bool{vercel: true})
	if err := session.Remove(e.p.SessionsDir(), os.Getpid()); err != nil {
		t.Fatal(err)
	}
	syncAll(t, e)
	expect(t, "the session is over", settings, map[string]bool{figma: false, vercel: true})
}

func TestStatusListsSwitches(t *testing.T) {
	e := setup(t)
	withSettings(t, &e, figma)
	status, err := e.app.Status(e.app.Global(), false)
	if err != nil {
		t.Fatal(err)
	}
	want := []Switch{{Name: figma, State: "on", Sync: "off"}, {Name: vercel, State: "on"}}
	if !reflect.DeepEqual(status.Switches, want) {
		t.Errorf("before the sync: %+v", status.Switches)
	}
	syncAll(t, e)
	status, _ = e.app.Status(e.app.Global(), false)
	want = []Switch{{Name: figma, State: "off"}, {Name: vercel, State: "on"}}
	if !reflect.DeepEqual(status.Switches, want) {
		t.Errorf("after the sync: %+v", status.Switches)
	}
}

func TestRunSwitchesOffWhatAnEarlierRunLeftOn(t *testing.T) {
	e := setup(t)
	settings := withSettings(t, &e, figma)
	sessions := e.p.SessionsDir()
	if err := session.Write(sessions, os.Getppid(), session.Session{Switches: []string{figma}}); err != nil {
		t.Fatal(err)
	}
	syncAll(t, e)
	if _, err := e.app.Run([]string{figma}, []string{"true"}); err != nil {
		t.Fatal(err)
	}
	expect(t, "another session still needs it", settings, map[string]bool{vercel: true})
	if err := session.Remove(sessions, os.Getppid()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Run([]string{figma}, []string{"true"}); err != nil {
		t.Fatal(err)
	}
	expect(t, "no session needs it", settings, map[string]bool{figma: false, vercel: true})
}

func TestRunWithoutSwitchesDoesNotReadTheSettings(t *testing.T) {
	e := setup(t)
	settings := withSettings(t, &e)
	write(t, settings, "not json")
	if code, err := e.app.Run([]string{"alpha"}, []string{"true"}); err != nil || code != 0 {
		t.Errorf("run: %d %v", code, err)
	}
}

func TestRemoveDoesNotTakeAPluginForASkillOfTheSource(t *testing.T) {
	e := setup(t)
	withSettings(t, &e, "plugin:alpha@skills")
	if _, err := e.app.Remove(e.app.Global(), false, false, "skills:skills"); err != nil {
		t.Errorf("a marketplace that shares the source's name does not hold the source: %v", err)
	}
}
