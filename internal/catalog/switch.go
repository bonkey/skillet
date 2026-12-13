package catalog

import (
	"fmt"
	"strings"
)

// "connector:name" is a connector of the claude.ai account and
// "plugin:name@marketplace" a plugin of Claude Code. The account and Claude
// Code define them, so they have no entry in a catalog: skillet only switches
// them on and off.
const (
	ConnectorPrefix = "connector:"
	PluginPrefix    = "plugin:"
)

// IsSwitch reports whether a name stands for a connector or a plugin.
func IsSwitch(name string) bool {
	return strings.HasPrefix(name, ConnectorPrefix) || strings.HasPrefix(name, PluginPrefix)
}

// CheckSwitch rejects the name of a connector or plugin that is not complete.
func CheckSwitch(name string) error {
	if connector, ok := strings.CutPrefix(name, ConnectorPrefix); ok {
		if connector == "" {
			return fmt.Errorf("%q has no name", name)
		}
		if bare, ok := strings.CutPrefix(connector, "claude.ai "); ok {
			return fmt.Errorf("%q: leave out \"claude.ai\": %s%s", name, ConnectorPrefix, bare)
		}
		return nil
	}
	plugin, marketplace, _ := strings.Cut(strings.TrimPrefix(name, PluginPrefix), "@")
	if plugin == "" || marketplace == "" {
		return fmt.Errorf("%q: write a plugin with its marketplace, plugin:name@marketplace", name)
	}
	return nil
}
