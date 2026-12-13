package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/tailscale/hujson"

	"github.com/bonkey/skillet/internal/catalog"
)

const (
	OpSwitchOn   = "switch-on"
	OpSwitchOff  = "switch-off"
	OpSwitchKeep = "switch-keep" // the switch is already right
)

// The keys of Claude Code's settings that switch connectors and plugins; see
// https://code.claude.com/docs/en/settings-reference. A connector is off in
// every project while the denylist names it, and a project cannot lift that.
// enabledPlugins maps each installed plugin to its switch, and a project's
// value wins over the user's.
const (
	denyKey    = "deniedMcpServers"
	pluginsKey = "enabledPlugins"
	// accountPrefix starts the server name of every claude.ai connector.
	accountPrefix = "claude.ai "
)

// Settings is a settings file of Claude Code, opened for switching
// connectors and plugins.
type Settings struct {
	File    string
	doc     *jsonFile
	changed bool
}

// OpenSettings opens a settings file; a missing file is an empty one.
func OpenSettings(file string) (*Settings, error) {
	data, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	doc, err := parseJSONFile(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return &Settings{File: file, doc: doc}, nil
}

// Save writes the file when a switch changed.
func (s *Settings) Save() error {
	if !s.changed {
		return nil
	}
	s.changed = false
	return writeFile(s.File, s.doc.bytes())
}

// Action describes a switch that was turned.
func (s *Settings) Action(name string, on bool) Action {
	if on {
		return Action{OpSwitchOn, s.File, name}
	}
	return Action{OpSwitchOff, s.File, name}
}

// States maps the connectors the file switches off, and the plugins it
// lists, to whether they are on. A connector that is on leaves no trace.
func (s *Settings) States() (map[string]bool, error) {
	states := map[string]bool{}
	denied, err := s.denied()
	if err != nil {
		return nil, err
	}
	if denied != nil {
		for _, element := range denied.Elements {
			if name, ok := strings.CutPrefix(serverName(element), accountPrefix); ok {
				states[catalog.ConnectorPrefix+name] = false
			}
		}
	}
	plugins, err := s.doc.names([]string{pluginsKey})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.File, err)
	}
	for _, name := range plugins {
		value, _, err := s.doc.get([]string{pluginsKey}, name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.File, err)
		}
		states[catalog.PluginPrefix+name] = value != false
	}
	return states, nil
}

// Switch turns a connector or plugin on or off and reports whether that
// changed the file.
func (s *Settings) Switch(name string, on bool) (bool, error) {
	states, err := s.States()
	if err != nil {
		return false, err
	}
	now, listed := states[name]
	if connector, ok := strings.CutPrefix(name, catalog.ConnectorPrefix); ok {
		if listed != on {
			return false, nil
		}
		s.changed = true
		return true, s.deny(accountPrefix+connector, !on)
	}
	if listed && now == on {
		return false, nil
	}
	s.changed = true
	return true, s.doc.set([]string{pluginsKey}, strings.TrimPrefix(name, catalog.PluginPrefix), on)
}

// Forget takes a plugin's own value out of the file, which leaves it to the
// settings above, and reports whether there was one.
func (s *Settings) Forget(plugin string) (bool, error) {
	name := strings.TrimPrefix(plugin, catalog.PluginPrefix)
	if _, ok, err := s.doc.get([]string{pluginsKey}, name); err != nil || !ok {
		return false, err
	}
	s.changed = true
	return true, s.doc.remove([]string{pluginsKey}, name)
}

// denied returns the denylist, or nil when the file has none.
func (s *Settings) denied() (*hujson.Array, error) {
	member := findMember(s.doc.root.Value.(*hujson.Object), denyKey)
	if member == nil {
		return nil, nil
	}
	list, ok := member.Value.Value.(*hujson.Array)
	if !ok {
		return nil, fmt.Errorf("%s: %q is not a list", s.File, denyKey)
	}
	return list, nil
}

// serverName is the name an element of the denylist matches, if it matches
// by name.
func serverName(element hujson.Value) string {
	value := element.Clone()
	value.Standardize()
	var entry struct {
		ServerName string `json:"serverName"`
	}
	json.Unmarshal(value.Pack(), &entry)
	return entry.ServerName
}

// deny adds a server to the end of the denylist, on a line of its own, or
// takes it out. The other elements stay as they are, and a list that holds
// nothing more goes.
func (s *Settings) deny(server string, off bool) error {
	list, err := s.denied()
	if err != nil {
		return err
	}
	root := s.doc.root.Value.(*hujson.Object)
	if !off {
		list.Elements = slices.DeleteFunc(list.Elements, func(element hujson.Value) bool { return serverName(element) == server })
		if len(list.Elements) == 0 {
			return s.doc.remove(nil, denyKey)
		}
		list.Elements[len(list.Elements)-1].AfterExtra = nil
		return nil
	}
	if list == nil {
		list = &hujson.Array{AfterExtra: hujson.Extra("\n" + s.doc.unit)}
		s.doc.appendMember(root, 0, denyKey, list)
	}
	name, err := encode(server, "", "")
	if err != nil {
		return err
	}
	element, err := hujson.Parse([]byte(`{ "serverName": ` + string(name) + ` }`))
	if err != nil {
		return err
	}
	element.BeforeExtra = hujson.Extra("\n" + s.doc.unit + s.doc.unit)
	element.AfterExtra = nil
	if n := len(list.Elements); n > 0 {
		list.Elements[n-1].AfterExtra = nil
	}
	list.Elements = append(list.Elements, element)
	return nil
}
