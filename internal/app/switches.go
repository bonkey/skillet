package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bonkey/skillet/internal/catalog"
	"github.com/bonkey/skillet/internal/mcp"
	"github.com/bonkey/skillet/internal/session"
)

// switchAgent is the agent whose settings switch connectors and plugins.
const switchAgent = "claude-code"

// Switch is a connector or plugin in a Status.
type Switch struct {
	Name  string `json:"name"`
	State string `json:"state"` // "on" or "off"
	// Sync is the state the next sync gives it, when that is another one.
	Sync string `json:"sync,omitempty"`
}

// splitSwitches separates connectors and plugins from the catalog's names.
func splitSwitches(names []string) (switches, rest []string) {
	for _, name := range names {
		if catalog.IsSwitch(name) {
			switches = append(switches, name)
		} else {
			rest = append(rest, name)
		}
	}
	return switches, rest
}

// settingsOf is the settings file that switches a scope's connectors and
// plugins. A project's is the one Claude Code keeps out of git.
func (a *App) settingsOf(scope Scope) string {
	if scope.Project {
		return filepath.Join(scope.Root, ".claude", "settings.local.json")
	}
	return filepath.Join(a.Paths.Home, ".claude", "settings.json")
}

// checkSwitches rejects, before anything changes, the connectors and plugins
// a command cannot switch in the scope.
func (a *App) checkSwitches(scope Scope, save bool, names []string) error {
	if len(names) == 0 {
		return nil
	}
	if !slices.Contains(a.Catalog.Agents, switchAgent) {
		return fmt.Errorf("%s: only %s has connectors and plugins to switch, and it is not among the agents",
			strings.Join(names, ", "), switchAgent)
	}
	if save {
		return fmt.Errorf("%s: connectors and plugins have no entry to flag; list them under disabled in %s",
			strings.Join(names, ", "), a.Paths.LocalConfigFile())
	}
	installed, err := a.states(a.Global())
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := catalog.CheckSwitch(name); err != nil {
			return err
		}
		if strings.HasPrefix(name, catalog.ConnectorPrefix) {
			if scope.Project {
				return fmt.Errorf("%s: Claude Code switches connectors for all projects at once; drop -p, or use `skillet run`", name)
			}
			continue
		}
		if _, ok := installed[name]; !ok {
			return fmt.Errorf("%s is not installed for this user: %s does not list it", name, a.settingsOf(a.Global()))
		}
	}
	return nil
}

// states reads the switches of a scope's settings file.
func (a *App) states(scope Scope) (map[string]bool, error) {
	settings, err := mcp.OpenSettings(a.settingsOf(scope))
	if err != nil {
		return nil, err
	}
	return settings.States()
}

// listedSwitches maps the connectors and plugins that config.local.toml
// lists to whether it switches them on.
func (a *App) listedSwitches() map[string]bool {
	listed := map[string]bool{}
	if a.Overlay != nil {
		for _, names := range []struct {
			on   bool
			list []string
		}{{true, a.Overlay.Enabled}, {false, a.Overlay.Disabled}} {
			switches, _ := splitSwitches(names.list)
			for _, name := range switches {
				listed[name] = names.on
			}
		}
	}
	return listed
}

// syncSwitches gives the connectors and plugins that config.local.toml lists
// the state it lists. What skillet switched off and the file no longer lists
// goes on again, and so does what a running session needs. A switch that
// neither names stays as it is.
func (a *App) syncSwitches(report *SyncReport, dryRun bool) error {
	if !slices.Contains(a.Catalog.Agents, switchAgent) {
		return nil
	}
	owned, err := a.ownedSwitches()
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, name := range owned {
		want[name] = true
	}
	maps.Copy(want, a.listedSwitches())
	live, _ := session.Read(a.Paths.SessionsDir())
	for _, s := range live {
		for _, name := range s.Switches {
			want[name] = true
		}
	}
	return a.turn(report, want, dryRun)
}

// toggleSwitches turns the named connectors and plugins in the report's
// scope. In a project, a plugin that is switched off follows the global
// switch when that is off too, and otherwise is off for the project only.
func (a *App) toggleSwitches(report *SyncReport, on bool, names []string) error {
	if len(names) == 0 {
		return nil
	}
	if report.Scope.Project {
		return a.toggleInProject(report, on, names)
	}
	want, listed := map[string]bool{}, a.listedSwitches()
	var back []string
	for _, name := range names {
		want[name] = on
		// Without an entry in the file, a sync leaves what is on as it is.
		if state, ok := listed[name]; ok && state != on || !ok && !on {
			back = append(back, name)
		}
	}
	if err := a.turn(report, want, false); err != nil {
		return err
	}
	if len(back) > 0 {
		state, why := "on", "not listed under disabled in"
		if on {
			state, why = "off", "listed under disabled in"
		}
		report.Notes = append(report.Notes, fmt.Sprintf("%s: %s %s, so `skillet sync` switches it %s again",
			strings.Join(back, ", "), why, a.Paths.LocalConfigFile(), state))
	}
	return nil
}

func (a *App) toggleInProject(report *SyncReport, on bool, names []string) error {
	global, err := a.states(a.Global())
	if err != nil {
		return err
	}
	settings, err := mcp.OpenSettings(a.settingsOf(report.Scope))
	if err != nil {
		return err
	}
	for _, name := range names {
		change := func() (bool, error) { return settings.Switch(name, on) }
		if !on && !global[name] {
			change = func() (bool, error) { return settings.Forget(name) }
		}
		changed, err := change()
		if err != nil {
			return err
		}
		report.record(settings, name, on, changed)
	}
	return settings.Save()
}

// turn writes switches into the user's settings and remembers those it
// switched off. A plugin that is not installed has no switch and is noted.
func (a *App) turn(report *SyncReport, want map[string]bool, dryRun bool) error {
	if len(want) == 0 {
		return nil
	}
	owned, err := a.ownedSwitches()
	if err != nil {
		return err
	}
	settings, err := mcp.OpenSettings(a.settingsOf(a.Global()))
	if err != nil {
		return err
	}
	states, err := settings.States()
	if err != nil {
		return err
	}
	var gone []string
	for _, name := range slices.Sorted(maps.Keys(want)) {
		on := want[name]
		owned = slices.DeleteFunc(owned, func(other string) bool { return other == name })
		if _, installed := states[name]; !installed && strings.HasPrefix(name, catalog.PluginPrefix) {
			gone = append(gone, name)
			continue
		}
		changed, err := settings.Switch(name, on)
		if err != nil {
			return err
		}
		report.record(settings, name, on, changed)
		if !on {
			owned = append(owned, name)
		}
	}
	if len(gone) > 0 {
		report.Notes = append(report.Notes, fmt.Sprintf("%s: not installed for this user, so there is nothing to switch",
			strings.Join(gone, ", ")))
	}
	if dryRun {
		return nil
	}
	if err := settings.Save(); err != nil {
		return err
	}
	return a.saveOwnedSwitches(owned)
}

func (r *SyncReport) record(settings *mcp.Settings, name string, on, changed bool) {
	action := settings.Action(name, on)
	if changed {
		r.Switches = append(r.Switches, action)
		return
	}
	action.Op = mcp.OpSwitchKeep
	r.KeptSwitches = append(r.KeptSwitches, action)
}

// switchedOff returns those of the named switches that are off now, or that
// are on only because another session needs them.
func (a *App) switchedOff(names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	states, err := a.states(a.Global())
	if err != nil {
		return nil, err
	}
	maps.DeleteFunc(states, func(_ string, on bool) bool { return on })
	maps.Copy(states, a.listedSwitches())
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		on, known := states[name]
		return on || !known
	}), nil
}

// switchBack switches off again what a session had switched on, except what
// another running session needs.
func (a *App) switchBack(names []string) error {
	want := map[string]bool{}
	for _, name := range names {
		want[name] = false
	}
	live, _ := session.Read(a.Paths.SessionsDir())
	for _, s := range live {
		for _, name := range s.Switches {
			delete(want, name)
		}
	}
	return a.turn(&SyncReport{}, want, false)
}

// ownedSwitches lists the connectors and plugins skillet switched off.
func (a *App) ownedSwitches() ([]string, error) {
	data, err := os.ReadFile(a.Paths.SwitchStateFile())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var owned []string
	if err := json.Unmarshal(data, &owned); err != nil {
		return nil, fmt.Errorf("%s: %w", a.Paths.SwitchStateFile(), err)
	}
	return owned, nil
}

func (a *App) saveOwnedSwitches(owned []string) error {
	file := a.Paths.SwitchStateFile()
	if len(owned) == 0 {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	slices.Sort(owned)
	data, err := json.MarshalIndent(owned, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, append(data, '\n'), 0o644)
}

// switches lists the connectors and plugins of a scope for Status. The
// report is of a dry run, which tells what a sync would switch.
func (a *App) switches(report SyncReport) ([]Switch, error) {
	out := []Switch{}
	if !slices.Contains(a.Catalog.Agents, switchAgent) {
		return out, nil
	}
	states, err := a.states(report.Scope)
	if err != nil {
		return nil, err
	}
	planned := map[string]string{}
	for _, action := range report.Switches {
		planned[action.Name] = strings.TrimPrefix(action.Op, "switch-")
		if _, ok := states[action.Name]; !ok {
			states[action.Name] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(states)) {
		state := "off"
		if states[name] {
			state = "on"
		}
		out = append(out, Switch{Name: name, State: state, Sync: planned[name]})
	}
	return out, nil
}
