package catalog

import (
	"strings"
	"testing"
)

func TestCheckSwitch(t *testing.T) {
	for _, name := range []string{"connector:Figma", "connector:Google Docs", "plugin:vercel-plugin@vercel"} {
		if !IsSwitch(name) {
			t.Errorf("%s is a switch", name)
		}
		if err := CheckSwitch(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, hint := range map[string]string{
		"connector:":                "name",
		"connector:claude.ai Figma": "connector:Figma",
		"plugin:vercel-plugin":      "marketplace",
		"plugin:@vercel":            "marketplace",
		"plugin:vercel-plugin@":     "marketplace",
	} {
		if err := CheckSwitch(name); err == nil || !strings.Contains(err.Error(), hint) {
			t.Errorf("%s: got %v, want an error with %q", name, err, hint)
		}
	}
	for _, name := range []string{"mcp:exa", "@ios", "skills:x", "alpha", "alpha@skills"} {
		if IsSwitch(name) {
			t.Errorf("%s is no switch", name)
		}
	}
}

func TestOverrideLeavesSwitchesToTheirSettingsFile(t *testing.T) {
	c := New()
	if _, err := c.Override([]string{"plugin:a@b"}, []string{"connector:Figma"}); err != nil {
		t.Errorf("connectors and plugins need no catalog entry: %v", err)
	}
	if _, err := c.Override(nil, []string{"plugin:a"}); err == nil {
		t.Error("a malformed name is an error")
	}
}
