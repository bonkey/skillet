package catalog

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestOverlayListsBelongToTheLocalFile(t *testing.T) {
	if _, err := Parse([]byte("enabled = ['@p']\n")); err == nil || !strings.Contains(err.Error(), "config.local.toml") {
		t.Errorf("config.toml rejects the lists: %v", err)
	}
	file := filepath.Join(t.TempDir(), "config.local.toml")
	if over, err := LoadOverlay(file); over != nil || err != nil {
		t.Errorf("a missing overlay is nil: %v %v", over, err)
	}
	os.WriteFile(file, []byte("enabled = ['@p']\ndisabled = ['a']\n"), 0o644)
	over, err := LoadOverlay(file)
	if err != nil || !reflect.DeepEqual(over.Enabled, []string{"@p"}) || !reflect.DeepEqual(over.Disabled, []string{"a"}) || over.Agents != nil {
		t.Fatalf("the overlay holds the lists and no agents: %+v %v", over, err)
	}
	os.WriteFile(file, []byte("gist = 'x'\n"), 0o644)
	if _, err := LoadOverlay(file); err == nil || !strings.Contains(err.Error(), "config.toml") {
		t.Errorf("the overlay rejects gist and includes: %v", err)
	}
}

func TestManifestTakesTheEnabledListOnly(t *testing.T) {
	text := "enabled = ['skills:Axiom', '@ios']\n\n[[packs]]\nname = 'p'\ndescription = 'P'\nskills = ['a']\n"
	c, err := ParseManifest([]byte(text))
	if err != nil || !reflect.DeepEqual(c.Enabled, []string{"skills:Axiom", "@ios"}) {
		t.Fatalf("a manifest holds the enabled list: %+v %v", c, err)
	}
	if data, err := c.Encode(); err != nil || !strings.HasPrefix(string(data), "agents = ['claude-code']\nenabled = ['skills:Axiom', '@ios']\n\n[[packs]]") {
		t.Errorf("the list is written among the top-level keys:\n%s %v", data, err)
	}
	if _, err := Parse([]byte(text)); err == nil || !strings.Contains(err.Error(), "the enabled and disabled lists belong in config.local.toml") {
		t.Errorf("config.toml still rejects the list: %v", err)
	}
	if _, err := ParseManifest([]byte("disabled = ['a']\n")); err == nil || !strings.Contains(err.Error(), "the disabled list belongs in config.local.toml") {
		t.Errorf("a manifest rejects the disabled list: %v", err)
	}
	file := writeTemp(t, text)
	if c, err := LoadManifest(file); err != nil || len(c.Enabled) != 2 {
		t.Errorf("LoadManifest reads the list: %+v %v", c, err)
	}
	if _, err := Load(file); err == nil || !strings.Contains(err.Error(), "config.local.toml") {
		t.Errorf("Load reads a catalog file, which takes no list: %v", err)
	}
}

func TestOverlayReplacesAndAdds(t *testing.T) {
	base, err := Parse([]byte(`
agents = ['codex']

[[packs]]
name = "p"
description = "P"
skills = ["a"]

[[skills]]
url = "https://x/acme/skills.git"
only = ["a"]

[[mcps]]
url = "https://mcp.exa.ai/mcp"

[[secrets]]
account = "a"
vault = "v"
item = "i"
`))
	if err != nil {
		t.Fatal(err)
	}
	over, err := LoadOverlay(writeTemp(t, `
[[packs]]
name = "q"
description = "Q"
skills = ["a"]

[[mcps]]
name = "exa"
url = "https://proxy.example/exa"

[[secrets]]
account = "b"
vault = "v"
item = "j"
`))
	if err != nil {
		t.Fatal(err)
	}
	c, err := Overlay(base, over)
	if err != nil {
		t.Fatal(err)
	}
	if c.MCPs["exa"].URL != "https://proxy.example/exa" || len(c.MCPs) != 1 {
		t.Errorf("a same-named server is replaced: %+v", c.MCPs)
	}
	if c.Packs["q"] == nil || c.Packs["p"] == nil {
		t.Errorf("a new pack is added: %v", c.PackNames())
	}
	if len(c.Secrets) != 2 || !reflect.DeepEqual(c.Agents, []string{"codex"}) {
		t.Errorf("secrets are appended and agents kept: %+v %v", c.Secrets, c.Agents)
	}
	if base.MCPs["exa"].URL != "https://mcp.exa.ai/mcp" {
		t.Error("the base is untouched")
	}
	over.Agents = []string{"zed"}
	if c, _ = Overlay(base, over); !reflect.DeepEqual(c.Agents, []string{"zed"}) {
		t.Errorf("agents listed in the overlay win: %v", c.Agents)
	}
}

func TestOverrideFlipsFlags(t *testing.T) {
	c, err := Parse([]byte(`
[[packs]]
name = "p"
description = "P"
enabled = false
skills = ["a"]

[[skills]]
url = "https://x/acme/skills.git"
only = ["a", "b", { name = "c", enabled = false }]

[[mcps]]
url = "https://mcp.exa.ai/mcp"
enabled = false
`))
	if err != nil {
		t.Fatal(err)
	}
	if skipped, err := c.Override([]string{"@p", "mcp:exa", "c", "b"}, []string{"b"}); err != nil || len(skipped) != 0 {
		t.Fatal(err, skipped)
	}
	got := c.Declared(everything)
	want := Set{Skills: []string{"a", "c"}, MCPs: []string{"exa"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("enabled switches on, disabled wins for b:\n got %+v\nwant %+v", got, want)
	}
	skipped, err := c.Override([]string{"zz", "b@other"}, []string{"@nope", "a"})
	if err != nil {
		t.Fatalf("an unknown name is no error: %v", err)
	}
	wantSkipped := []string{`unknown skill "zz"`, `skill "b" comes from skills, not from other`, `unknown pack "nope"`}
	if !reflect.DeepEqual(skipped, wantSkipped) {
		t.Errorf("the names the catalog lacks are skipped:\n got %q\nwant %q", skipped, wantSkipped)
	}
	want.Skills = []string{"c"}
	if got := c.Declared(everything); !reflect.DeepEqual(got, want) {
		t.Errorf("the known names still apply, the skipped ones change nothing:\n got %+v\nwant %+v", got, want)
	}
}

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "config.local.toml")
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestGitProtocol(t *testing.T) {
	if _, err := Parse([]byte("git_protocol = 'git'\n")); err == nil || !strings.Contains(err.Error(), "git_protocol") {
		t.Errorf("an unknown protocol is refused: %v", err)
	}
	base, err := Parse([]byte("git_protocol = 'https'\n"))
	if err != nil {
		t.Fatal(err)
	}
	over, err := LoadOverlay(writeTemp(t, "git_protocol = 'ssh'\n"))
	if err != nil {
		t.Fatal(err)
	}
	merged, err := Overlay(base, over)
	if err != nil || merged.GitProtocol != "ssh" {
		t.Fatalf("the overlay sets the protocol: %q %v", merged.GitProtocol, err)
	}
	if merged, _ = Overlay(base, New()); merged.GitProtocol != "https" {
		t.Errorf("an overlay without it keeps the base's: %q", merged.GitProtocol)
	}
	included, _ := Parse([]byte("git_protocol = 'ssh'\n"))
	if merged, err = Merge(base, []string{"g"}, []*Catalog{included}); err != nil || merged.GitProtocol != "https" {
		t.Errorf("an included catalog does not choose the protocol: %q %v", merged.GitProtocol, err)
	}
}
