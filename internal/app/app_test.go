package app

import (
	"fmt"
	"github.com/bonkey/skillet/internal/link"
	"github.com/bonkey/skillet/internal/mcp"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bonkey/skillet/internal/paths"
	"github.com/bonkey/skillet/internal/source"
)

func write(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

type env struct {
	app    *App
	origin string // git repository acting as the remote acme/skills: the source "skills"
	p      paths.Paths
}

func setup(t *testing.T) env {
	t.Helper()
	root := t.TempDir()
	origin := filepath.Join(root, "remotes", "acme", "skills")
	for _, name := range []string{"alpha", "beta"} {
		write(t, filepath.Join(origin, "skills", name, "SKILL.md"),
			fmt.Sprintf("---\nname: %s\ndescription: The %s skill\n---\n", name, name))
	}
	write(t, filepath.Join(origin, "skills/alpha/reference/notes.md"), "notes\n")
	git(t, origin, "init", "-q", "-b", "main")
	git(t, origin, "add", "-A")
	git(t, origin, "commit", "-q", "-m", "init")

	p := paths.Paths{
		Home:   filepath.Join(root, "home"),
		Config: filepath.Join(root, "home", ".config", "skillet"),
		Data:   filepath.Join(root, "home", ".local", "share", "skillet"),
		Cwd:    filepath.Join(root, "home", "work", "project"),
	}
	if err := os.MkdirAll(p.Cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	a, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	return env{app: a, origin: origin, p: p}
}

// config is a catalog with the origin as its source, in the pack "acme".
// Without a list of skills, the source takes all it offers. The tail goes
// into the pack, so "enabled = false" there switches the pack off.
func (e env) config(skills, tail string) string {
	members := "skills = ['alpha', 'beta']"
	if skills == "" {
		members = "skills = ['skills']"
	}
	return fmt.Sprintf("agents = ['claude-code']\n\n[[skills]]\nurl = %q\n%s\n\n"+
		"[[packs]]\nname = 'acme'\ndescription = 'Acme skills'\n%s\n%s", e.origin, skills, members, tail)
}

// add writes a catalog with alpha and beta, optionally declared enabled,
// and syncs the global scope.
func (e *env) add(t *testing.T, enable bool) {
	t.Helper()
	tail := "enabled = false\n"
	if enable {
		tail = ""
	}
	e.open(t, e.config("only = ['alpha', 'beta']", tail))
}

func (e *env) open(t *testing.T, config string) {
	t.Helper()
	write(t, e.p.ConfigFile(), config)
	a, err := OpenWith(e.p, e.app.Gists)
	if err != nil {
		t.Fatal(err)
	}
	a.OnePassword = e.app.OnePassword
	e.app = a
	if _, err := a.Sync(a.Global(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
}

func isLink(path string) bool {
	_, err := os.Readlink(path)
	return err == nil
}

func TestEnableAndDisableChangeLinksOnly(t *testing.T) {
	e := setup(t)
	global := filepath.Join(e.p.Home, ".claude", "skills")

	e.add(t, false)
	if isLink(filepath.Join(global, "alpha")) {
		t.Fatal("skills start disabled")
	}
	before, _ := os.ReadFile(e.p.ConfigFile())
	if _, err := e.app.Toggle(e.app.Global(), true, false, "@acme"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.Readlink(filepath.Join(global, "alpha")); got != filepath.Join(e.p.RepoDir("skills"), "skills", "alpha") {
		t.Fatalf("the link goes straight into the clone: %q", got)
	}
	if _, err := os.Stat(filepath.Join(global, "alpha", "reference", "notes.md")); err != nil {
		t.Fatal("the whole skill folder must be reachable through the link")
	}
	if _, err := e.app.Toggle(e.app.Global(), false, false, "beta"); err != nil {
		t.Fatal(err)
	}
	if isLink(filepath.Join(global, "beta")) || !isLink(filepath.Join(global, "alpha")) {
		t.Fatal("disable beta: wrong links")
	}
	if after, _ := os.ReadFile(e.p.ConfigFile()); string(after) != string(before) {
		t.Errorf("the config file was written:\n%s", after)
	}

	// The links are the state: a reopened app sees it.
	reopened, err := Open(e.p)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := reopened.Enabled(reopened.Global()); !reflect.DeepEqual(got, []string{"alpha"}) {
		t.Errorf("enabled after reopen: %v", got)
	}
	if found, ok := reopened.Index.Lookup(reopened.Catalog, "alpha"); !ok || found.Description != "The alpha skill" {
		t.Errorf("description comes from the skill: %+v", found)
	}
}

func TestToggleTakesSkillFoldersAsStatusPrintsThem(t *testing.T) {
	e := setup(t)
	write(t, filepath.Join(e.origin, "skills", "alpha-two", "SKILL.md"), "---\nname: alpha-two\ndescription: Another\n---\n")
	git(t, e.origin, "add", "-A")
	git(t, e.origin, "commit", "-q", "-m", "alpha-two")
	e.open(t, e.config("", ""))
	global := filepath.Join(e.p.Home, ".claude", "skills")
	linked := func() []string {
		var out []string
		for _, name := range []string{"alpha", "alpha-two", "beta"} {
			if isLink(filepath.Join(global, name)) {
				out = append(out, name)
			}
		}
		return out
	}

	if _, err := e.app.Toggle(e.app.Global(), false, false, "skills/skills/al"); err != nil || !reflect.DeepEqual(linked(), []string{"beta"}) {
		t.Fatalf("a folder prefix takes every skill below it: %v %v", linked(), err)
	}
	if _, err := e.app.Toggle(e.app.Global(), true, false, "skills/skills/alpha"); err != nil || !reflect.DeepEqual(linked(), []string{"alpha", "beta"}) {
		t.Fatalf("a whole folder takes that skill only: %v %v", linked(), err)
	}
	if _, err := e.app.Toggle(e.app.Global(), false, false, "skills/other"); err == nil || !strings.Contains(err.Error(), "skills/other") {
		t.Fatalf("a folder that holds no skill is an error: %v", err)
	}
	if _, err := e.app.Toggle(e.app.Global(), false, true, "skills/skills/b"); err != nil || !reflect.DeepEqual(linked(), []string{"alpha"}) {
		t.Fatalf("disable --save with a folder: %v %v", linked(), err)
	}
	if report, err := e.app.Sync(e.app.Global(), SyncOptions{}); err != nil || !reflect.DeepEqual(linked(), []string{"alpha", "alpha-two"}) {
		t.Fatalf("--save switches the skills below the folder off in the file: %v %+v %v\n%s", linked(), report, err, read(t, e.p.ConfigFile()))
	}
}

func TestMatchingFindsSkillsByARegexpOverTheirFolders(t *testing.T) {
	e := setup(t)
	e.add(t, true)
	got, err := e.app.Matching(`^skills/skills/(al|be)`)
	slices.Sort(got)
	if err != nil || !reflect.DeepEqual(got, []string{"alpha", "beta"}) {
		t.Fatalf("matching: %v %v", got, err)
	}
	if got, err := e.app.Matching(`ta$`); err != nil || !reflect.DeepEqual(got, []string{"beta"}) {
		t.Fatalf("an unanchored start: %v %v", got, err)
	}
	if _, err := e.app.Matching(`^alpha`); err == nil || !strings.Contains(err.Error(), "^alpha") {
		t.Fatalf("an expression that matches no folder is an error: %v", err)
	}
	if _, err := e.app.Matching(`skills/(`); err == nil {
		t.Fatal("an invalid expression is an error")
	}
}

func TestSyncEnablesWhatIsDeclaredAndFlagsTheRest(t *testing.T) {
	e := setup(t)
	global := filepath.Join(e.p.Home, ".claude", "skills")
	e.open(t, e.config("only = ['alpha', { name = 'beta', enabled = false }]", ""))
	if !isLink(filepath.Join(global, "alpha")) || isLink(filepath.Join(global, "beta")) {
		t.Fatal("sync links what the config switches on")
	}
	if _, err := e.app.Toggle(e.app.Global(), true, false, "beta"); err != nil {
		t.Fatal(err)
	}
	report, err := e.app.Toggle(e.app.Global(), false, false, "alpha")
	if err != nil || len(report.Notes) != 1 || !strings.Contains(report.Notes[0], "alpha") || !strings.Contains(report.Notes[0], "--save") {
		t.Fatalf("disabling a skill the config switches on says that sync brings it back: %+v %v", report, err)
	}

	report, err = e.app.Sync(e.app.Global(), SyncOptions{})
	if err != nil || !reflect.DeepEqual(report.Extra, []string{"beta"}) {
		t.Fatalf("beta is extra: %+v %v", report, err)
	}
	if !isLink(filepath.Join(global, "alpha")) || !isLink(filepath.Join(global, "beta")) {
		t.Fatal("sync brings alpha back and keeps beta")
	}
	if report, _ = e.app.Sync(e.app.Global(), SyncOptions{}); len(report.Actions) != 0 {
		t.Errorf("sync is idempotent: %+v", report.Actions)
	}

	report, err = e.app.Sync(e.app.Global(), SyncOptions{Remove: true})
	if err != nil || len(report.Extra) != 0 || isLink(filepath.Join(global, "beta")) || !isLink(filepath.Join(global, "alpha")) {
		t.Fatalf("remove disables what is not declared: %+v %v", report, err)
	}
}

func TestSyncGivesANewAgentTheSameLinks(t *testing.T) {
	e := setup(t)
	e.add(t, false)
	if _, err := e.app.Toggle(e.app.Global(), true, false, "alpha"); err != nil {
		t.Fatal(err)
	}
	e.app.UseAgents([]string{"claude-code", "codex"})
	if _, err := e.app.Sync(e.app.Global(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(e.p.RepoDir("skills"), "skills", "alpha")
	if got, _ := os.Readlink(filepath.Join(e.p.Home, ".codex", "skills", "alpha")); got != want {
		t.Errorf("codex link: %q", got)
	}

	e.app.UseAgents([]string{"codex"})
	if _, err := e.app.Toggle(e.app.Global(), false, false, "alpha"); err != nil {
		t.Fatal(err)
	}
	if isLink(filepath.Join(e.p.Home, ".codex", "skills", "alpha")) || !isLink(filepath.Join(e.p.Home, ".claude", "skills", "alpha")) {
		t.Error("with agents given, only their directories change")
	}
}

func TestForceReplacesConflictingEntries(t *testing.T) {
	e := setup(t)
	e.add(t, false)
	blocked := filepath.Join(e.p.Home, ".claude", "skills", "alpha")
	os.MkdirAll(filepath.Join(blocked, "stale"), 0o755)

	report, err := e.app.Toggle(e.app.Global(), true, false, "alpha")
	if err != nil || isLink(blocked) || len(report.Actions) == 0 {
		t.Fatalf("without force the folder stays: %+v %v", report, err)
	}
	e.app.Force = true
	if _, err := e.app.Toggle(e.app.Global(), true, false, "alpha"); err != nil || !isLink(blocked) {
		t.Fatalf("with force the folder is replaced by the link: %v", err)
	}
}

func TestSyncClearAndPurge(t *testing.T) {
	e := setup(t)
	withServers(t, &e)
	if _, err := e.app.Toggle(e.app.Global(), true, false, "@ios"); err != nil {
		t.Fatal(err)
	}
	global, claude := filepath.Join(e.p.Home, ".claude", "skills"), filepath.Join(e.p.Home, ".claude.json")
	os.MkdirAll(filepath.Join(global, "hand"), 0o755)
	write(t, claude, strings.Replace(read(t, claude), "\"mcpServers\": {", "\"mcpServers\": {\n    \"mine\": {\"command\": \"untouched\"},", 1))

	report, err := e.app.Sync(e.app.Global(), SyncOptions{Purge: true, DryRun: true})
	if err != nil || len(report.Actions) != 1 || report.Actions[0].Op != link.OpDelete || len(report.MCP) != 1 || report.MCP[0].Op != mcp.OpDelete {
		t.Fatalf("a dry purge plans the deletions: %+v %v", report, err)
	}
	if _, err := os.Stat(filepath.Join(global, "hand")); err != nil || !strings.Contains(read(t, claude), "untouched") {
		t.Fatal("a dry run deletes nothing")
	}
	if _, err := e.app.Sync(e.app.Global(), SyncOptions{Purge: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(global, "hand")); !os.IsNotExist(err) || strings.Contains(read(t, claude), "untouched") {
		t.Fatal("purge deletes the folder and the entry skillet does not manage")
	}
	if !isLink(filepath.Join(global, "alpha")) || !strings.Contains(read(t, claude), "simctl") {
		t.Fatal("purge leaves what skillet manages")
	}

	if _, err := e.app.Sync(e.app.Global(), SyncOptions{DisableAll: true}); err != nil {
		t.Fatal(err)
	}
	if isLink(filepath.Join(global, "alpha")) || strings.Contains(read(t, claude), "simctl") {
		t.Fatal("disable-all disables everything skillet manages")
	}
	if report, _ := e.app.Sync(e.app.Global(), SyncOptions{}); len(report.Actions)+len(report.MCP) != 0 {
		t.Errorf("both packs are off in the config, so a plain sync changes nothing: %+v", report)
	}
}

func TestSourcePathLimitsTheSkills(t *testing.T) {
	e := setup(t)
	write(t, filepath.Join(e.origin, "apps/extra/alpha/SKILL.md"), "---\nname: alpha\ndescription: Alpha, the extra one\n---\n")
	write(t, filepath.Join(e.origin, "apps/extra/gamma/SKILL.md"), "---\nname: gamma\ndescription: The gamma skill\n---\n")
	git(t, e.origin, "add", "-A")
	git(t, e.origin, "commit", "-q", "-m", "extra")
	e.open(t, fmt.Sprintf("agents = ['claude-code']\n\n[[skills]]\nurl = %q\npath = 'apps/extra'\n\n"+
		"[[packs]]\nname = 'acme'\ndescription = 'Acme skills'\nskills = ['skills']\n", e.origin))
	dir := filepath.Join(e.p.Home, ".claude", "skills")
	for name, want := range map[string]string{"alpha": "apps/extra/alpha", "gamma": "apps/extra/gamma"} {
		target, err := os.Readlink(filepath.Join(dir, name))
		if err != nil || target != filepath.Join(e.p.RepoDir("skills"), want) {
			t.Errorf("%s -> %s, want %s (%v)", name, target, want, err)
		}
	}
	if isLink(filepath.Join(dir, "beta")) {
		t.Error("beta is outside the path and must not be linked")
	}
	if got := e.app.Sources()[0]; got.Path != "apps/extra" {
		t.Errorf("the sources view lacks the path: %+v", got)
	}
}

func TestSyncDisablesOneKind(t *testing.T) {
	e := setup(t)
	withServers(t, &e)
	on := true
	e.app.Local.Packs["ios"].Enabled = &on
	if err := e.app.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Sync(e.app.Global(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	alpha, claude := filepath.Join(e.p.Home, ".claude", "skills", "alpha"), filepath.Join(e.p.Home, ".claude.json")
	if !isLink(alpha) || !strings.Contains(read(t, claude), "simctl") {
		t.Fatal("the pack is on: its skill is linked and its server written")
	}

	report, err := e.app.Sync(e.app.Global(), SyncOptions{DisableMCPs: true})
	if err != nil {
		t.Fatal(err)
	}
	if !isLink(alpha) || strings.Contains(read(t, claude), "simctl") {
		t.Fatal("DisableMCPs removes the servers and leaves the links")
	}
	if len(report.Extra) != 0 || len(report.Notes) != 1 || !strings.Contains(report.Notes[0], "mcp:simctl, mcp:tavily: on in") {
		t.Errorf("the removed servers are not extra, and a note says the config switches them on: %+v", report)
	}

	report, err = e.app.Sync(e.app.Global(), SyncOptions{DisableSkills: true})
	if err != nil {
		t.Fatal(err)
	}
	if isLink(alpha) || !strings.Contains(read(t, claude), "simctl") {
		t.Fatal("DisableSkills unlinks the skills and writes the servers back")
	}
	if len(report.Notes) != 1 || !strings.Contains(report.Notes[0], "alpha: on in") {
		t.Errorf("a note names the unlinked skills: %+v", report)
	}
}

func TestLocalOverlay(t *testing.T) {
	e := setup(t)
	withServers(t, &e)
	write(t, e.p.LocalConfigFile(), `
enabled = ["@ios"]
disabled = ["beta", "mcp:tavily"]

[[packs]]
name = "mine"
description = "Only here"
skills = ["alpha"]

[[mcps]]
name = "simctl"
command = ["uvx", "simctl-mcp"]
`)
	e.open(t, read(t, e.p.ConfigFile()))
	a := e.app
	global := filepath.Join(e.p.Home, ".claude", "skills")
	if !isLink(filepath.Join(global, "alpha")) || isLink(filepath.Join(global, "beta")) {
		t.Fatal("the overlay switches the pack on and beta off")
	}
	if !strings.Contains(read(t, filepath.Join(e.p.Home, ".claude.json")), "uvx") {
		t.Error("the overlay's server definition replaces the catalog's")
	}
	if got := a.Declared(a.Global()); !reflect.DeepEqual(got.MCPs, []string{"simctl"}) {
		t.Errorf("a disabled server is off: %+v", got)
	}
	if a.Catalog.Packs["mine"] == nil || a.Local.Packs["mine"] != nil {
		t.Error("the overlay's pack is in the merged catalog and not in the file that is saved")
	}
	if _, err := a.Toggle(a.Global(), false, true, "@mine"); err == nil || !strings.Contains(err.Error(), "config.local.toml") {
		t.Errorf("--save refuses an entry of the overlay: %v", err)
	}
	if _, err := a.Toggle(a.Global(), false, true, "@ios"); err == nil || !strings.Contains(err.Error(), "listed in") {
		t.Errorf("--save refuses a name the overlay's lists decide: %v", err)
	}
	if _, err := a.Toggle(a.Global(), false, true, "alpha"); err != nil || !strings.Contains(read(t, e.p.ConfigFile()), "enabled = false") {
		t.Errorf("--save writes config.toml for the entries the overlay leaves alone: %v", err)
	}

	write(t, e.p.LocalConfigFile(), "enabled = ['@nope']\n")
	again, err := OpenWith(e.p, a.Gists)
	if err != nil {
		t.Fatalf("an unknown name is no error: %v", err)
	}
	if want := e.p.LocalConfigFile() + `: unknown pack "nope"; skipped`; !reflect.DeepEqual(again.Warnings, []string{want}) {
		t.Errorf("an unknown name is a warning that names the file: %q", again.Warnings)
	}
	if err := again.Reindex(); err != nil || len(again.Warnings) != 1 {
		t.Errorf("another pass over the lists warns once: %v %q", err, again.Warnings)
	}
}

func TestTheOverlayListsFollowTheSkillsTheRepositoryOffers(t *testing.T) {
	e := setup(t)
	write(t, e.p.LocalConfigFile(), "disabled = ['beta', 'gamma']\n")
	e.open(t, e.config("", ""))
	file := e.p.LocalConfigFile()
	if want := []string{file + `: unknown skill "gamma"; skipped`}; !reflect.DeepEqual(e.app.Warnings, want) {
		t.Errorf("only gamma is unknown once the source is cloned: %q", e.app.Warnings)
	}
	global := filepath.Join(e.p.Home, ".claude", "skills")
	if !isLink(filepath.Join(global, "alpha")) || isLink(filepath.Join(global, "beta")) {
		t.Error("the names the catalog knows still apply")
	}

	// The repository gains gamma and drops beta.
	write(t, filepath.Join(e.origin, "skills/gamma/SKILL.md"), "---\nname: gamma\ndescription: The gamma skill\n---\n")
	git(t, e.origin, "rm", "-q", "-r", "skills/beta")
	git(t, e.origin, "add", "-A")
	git(t, e.origin, "commit", "-q", "-m", "gamma replaces beta")
	if _, err := e.app.Update(false); err != nil {
		t.Fatalf("a listed skill that leaves its repository is no error: %v", err)
	}
	if want := []string{file + `: unknown skill "beta"; skipped`}; !reflect.DeepEqual(e.app.Warnings, want) {
		t.Errorf("the warnings follow the catalog: %q", e.app.Warnings)
	}
	if isLink(filepath.Join(global, "gamma")) {
		t.Error("gamma is off, as the list says")
	}
	if _, err := OpenWith(e.p, e.app.Gists); err != nil {
		t.Errorf("the next command opens: %v", err)
	}
}

func TestViewFilter(t *testing.T) {
	view := View{
		Packs: []PackView{
			{Name: "apple", Description: "Building for iOS", Skills: []string{"docc", "pr"}},
			{Name: "git", Description: "Version control", Skills: []string{"pr", "rebase"}},
		},
		Skills: map[string]SkillView{
			"docc":   {Name: "docc", Folder: "acme/apple/docc", Description: "Swift DocC documentation markup", Global: true},
			"pr":     {Name: "pr", Folder: "acme/git/pull-request", Description: "Create and update pull requests"},
			"rebase": {Name: "rebase", Folder: "tools/rebase", Description: "Rebase a branch and resolve conflicts", Project: true},
		},
	}
	names := func(v View) []string {
		var out []string
		for _, pack := range v.Packs {
			for _, skill := range pack.Skills {
				out = append(out, pack.Name+"/"+skill)
			}
		}
		return out
	}
	tests := []struct {
		name    string
		pack    string
		enabled bool
		terms   []string
		want    []string
	}{
		{"no filter", "", false, nil, []string{"apple/docc", "apple/pr", "git/pr", "git/rebase"}},
		{"case-insensitive word in a description", "", false, []string{"SWIFT"}, []string{"apple/docc"}},
		{"every term must match", "", false, []string{"pull", "update"}, []string{"apple/pr", "git/pr"}},
		{"alternatives in one term", "", false, []string{"docc|rebase"}, []string{"apple/docc", "git/rebase"}},
		{"a pack's name and description count for its skills", "", false, []string{"ios"}, []string{"apple/docc", "apple/pr"}},
		{"combined with enabled and pack", "git", true, []string{"re"}, []string{"git/rebase"}},
		{"a term that is no regular expression is taken literally", "", false, []string{"(pull"}, nil},
		{"part of a skill's folder", "", false, []string{"acme/git/pu"}, []string{"apple/pr", "git/pr"}},
		{"a regular expression over the folder", "", false, []string{"^acme/.*/docc$"}, []string{"apple/docc"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := view.Filter(tt.pack, tt.enabled, tt.terms)
			if !reflect.DeepEqual(names(got), tt.want) {
				t.Errorf("got %v, want %v", names(got), tt.want)
			}
			for _, pack := range got.Packs {
				for _, skill := range pack.Skills {
					if _, ok := got.Skills[skill]; !ok {
						t.Errorf("%s is listed in a pack but missing from the skills", skill)
					}
				}
			}
		})
	}
}

func TestSourceThatTakesAllSkills(t *testing.T) {
	e := setup(t)
	e.open(t, e.config("", ""))
	global := filepath.Join(e.p.Home, ".claude", "skills")
	if !isLink(filepath.Join(global, "alpha")) || !isLink(filepath.Join(global, "beta")) {
		t.Fatal("all skills of the source are enabled")
	}

	// A skill the repository gains later joins the source and the pack.
	write(t, filepath.Join(e.origin, "skills/gamma/SKILL.md"), "---\nname: gamma\ndescription: The gamma skill\n---\n")
	git(t, e.origin, "add", "-A")
	git(t, e.origin, "commit", "-q", "-m", "add gamma")
	if _, err := e.app.Update(false); err != nil {
		t.Fatal(err)
	}
	if !e.app.Catalog.HasSkill("gamma") {
		t.Fatal("gamma should be in the catalog after the update")
	}
	if !isLink(filepath.Join(global, "gamma")) {
		t.Error("the enabled pack covers the new skill")
	}
	reopened, _ := Open(e.p)
	if got, _ := reopened.Enabled(reopened.Global()); !reflect.DeepEqual(got, []string{"alpha", "beta", "gamma"}) {
		t.Errorf("enabled after reopen: %v", got)
	}
}

func TestProjectScope(t *testing.T) {
	e := setup(t)
	e.add(t, false)
	os.MkdirAll(filepath.Join(e.p.Cwd, ".git"), 0o755)
	scope, err := e.app.ProjectScope()
	if err != nil || scope.Root != e.p.Cwd {
		t.Fatalf("scope %+v", scope)
	}
	if _, err := e.app.Toggle(scope, true, false, "alpha"); err != nil {
		t.Fatal(err)
	}
	if !isLink(filepath.Join(e.p.Cwd, ".claude", "skills", "alpha")) {
		t.Error("project link missing")
	}
	if isLink(filepath.Join(e.p.Home, ".claude", "skills", "alpha")) {
		t.Error("project enable leaked into the global scope")
	}
	if _, err := os.Stat(filepath.Join(e.p.Cwd, paths.ManifestName)); !os.IsNotExist(err) {
		t.Error("enabling must not write a manifest")
	}

	// The repository is found from a subdirectory.
	sub := e.p
	sub.Cwd = filepath.Join(e.p.Cwd, "deep", "er")
	os.MkdirAll(sub.Cwd, 0o755)
	below, _ := Open(sub)
	if got, _ := below.ProjectScope(); got.Root != e.p.Cwd {
		t.Errorf("root from subdirectory: %s", got.Root)
	}
	if view, _ := below.View(); !view.Skills["alpha"].Project || view.Skills["alpha"].Global {
		t.Errorf("the view reads the project's links: %+v", view.Skills["alpha"])
	}

	home := e.p
	home.Cwd = e.p.Home
	atHome, _ := Open(home)
	if _, err := atHome.ProjectScope(); err == nil {
		t.Error("the home directory must not become a project")
	}
}

func TestProjectManifestIsACatalogOfItsOwn(t *testing.T) {
	e := setup(t)
	e.open(t, "agents = ['claude-code', 'codex']\n")
	write(t, filepath.Join(e.p.Cwd, paths.ManifestName), fmt.Sprintf(
		"[[skills]]\nurl = %q\nonly = ['alpha', { name = 'beta', enabled = false }]\n\n[[packs]]\nname = 'acme'\ndescription = 'Acme skills'\n"+
			"skills = ['alpha', 'beta']\n", e.origin))
	sub := e.p
	sub.Cwd = filepath.Join(e.p.Cwd, "deep")
	os.MkdirAll(sub.Cwd, 0o755)
	a, err := Open(sub)
	if err != nil {
		t.Fatal(err)
	}
	scope, _ := a.ProjectScope()
	if scope.Root != e.p.Cwd {
		t.Fatalf("the manifest marks the project root: %s", scope.Root)
	}
	if _, err := a.Sync(scope, SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(e.p.RepoDir("skills"), "skills", "alpha")
	for _, dir := range []string{".claude/skills", ".agents/skills"} {
		if got, _ := os.Readlink(filepath.Join(e.p.Cwd, dir, "alpha")); got != want {
			t.Errorf("%s/alpha -> %q", dir, got)
		}
		if isLink(filepath.Join(e.p.Cwd, dir, "beta")) {
			t.Errorf("%s/beta is excepted", dir)
		}
	}
	if _, err := a.Sync(a.Global(), SyncOptions{}); err != nil || isLink(filepath.Join(e.p.Home, ".claude", "skills", "alpha")) {
		t.Errorf("a manifest enables for its project only: %v", err)
	}
	if view, _ := a.View(); view.Skills["alpha"].From != paths.ManifestName || !view.Skills["alpha"].Project {
		t.Errorf("view: %+v", view.Skills["alpha"])
	}

	outside := e.p
	outside.Cwd = filepath.Join(e.p.Home, "other")
	os.MkdirAll(outside.Cwd, 0o755)
	if elsewhere, _ := Open(outside); elsewhere.Catalog.HasSkill("alpha") {
		t.Error("outside the project its catalog is unknown")
	}
}

func TestAManifestSourceTheCatalogHasUnderAnotherName(t *testing.T) {
	// The catalog's name sorts before the manifest's, then after it.
	for _, name := range []string{"acme", "zeta"} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			e.open(t, fmt.Sprintf("agents = ['claude-code']\n\n[[skills]]\nname = %q\nurl = %q\npath = 'skills'\n", name, e.origin))
			// The URL with .git names the same repository.
			write(t, filepath.Join(e.p.Cwd, paths.ManifestName), fmt.Sprintf(
				"enabled = ['skills:theirs', 'skills:nope']\n\n[[skills]]\nname = 'theirs'\nurl = %q\npath = 'skills'\n", e.origin+".git"))
			a, err := Open(e.p)
			if err != nil {
				t.Fatal(err)
			}
			scope, _ := a.ProjectScope()
			report, err := a.Sync(scope, SyncOptions{})
			if err != nil || len(report.Notes) != 1 || !strings.HasPrefix(report.Notes[0], "skills:nope:") {
				t.Fatalf("only the name no source has is a note: %q %v", report.Notes, err)
			}
			for _, skill := range []string{"alpha", "beta"} {
				want := filepath.Join(e.p.RepoDir(name), "skills", skill)
				if got, _ := os.Readlink(filepath.Join(e.p.Cwd, ".claude", "skills", skill)); got != want {
					t.Errorf("%s -> %q, want the catalog's clone", skill, got)
				}
			}
			if _, err := os.Stat(e.p.RepoDir("theirs")); !os.IsNotExist(err) {
				t.Error("the manifest's source has no clone of its own")
			}
			if report, err := a.Sync(a.Global(), SyncOptions{Remove: true}); err != nil || len(report.Actions) != 0 {
				t.Errorf("the global scope keeps the catalog's skills: %+v %v", report.Actions, err)
			}

			if _, err := a.Remove(scope, true, false, "skills:theirs"); err != nil {
				t.Fatalf("remove -p --sync of the manifest's name: %v", err)
			}
			if got := read(t, filepath.Join(e.p.Cwd, paths.ManifestName)); strings.Contains(got, "[[skills]]") {
				t.Errorf("the manifest drops its source:\n%s", got)
			}
			if isLink(filepath.Join(e.p.Cwd, ".claude", "skills", "alpha")) || !isLink(filepath.Join(e.p.Home, ".claude", "skills", "alpha")) {
				t.Error("the project's links go, the global ones stay")
			}
			if _, err := os.Stat(e.p.RepoDir(name)); err != nil {
				t.Errorf("the catalog's clone stays: %v", err)
			}
		})
	}
}

func TestTheManifestEntryOfACatalogSourceSwitchesItOn(t *testing.T) {
	e := setup(t)
	// The catalog switches its source off.
	e.open(t, fmt.Sprintf("agents = ['claude-code']\n\n[[skills]]\nname = 'acme'\nurl = %q\npath = 'skills'\nenabled = false\n", e.origin))
	manifest := filepath.Join(e.p.Cwd, paths.ManifestName)
	table := fmt.Sprintf("[[skills]]\nname = 'theirs'\nurl = %q\npath = 'skills'\n", e.origin)
	for _, c := range []struct {
		text string
		want []string
	}{
		{table, []string{"alpha", "beta"}},
		{table + "only = ['alpha']\n", []string{"alpha"}},
		{table + "only = [{ name = 'beta', enabled = false }]\n", []string{"alpha"}},
		{table + "enabled = false\n", nil},
		{"enabled = ['skills:theirs']\n\n" + table + "enabled = false\n", []string{"alpha", "beta"}},
		{"[[packs]]\nname = 'off'\ndescription = 'Off'\nskills = ['beta']\nenabled = false\n\n" + table, []string{"alpha"}},
	} {
		write(t, manifest, c.text)
		a, err := Open(e.p)
		if err != nil {
			t.Fatal(err)
		}
		scope, _ := a.ProjectScope()
		if got := a.Declared(scope).Skills; !slices.Equal(got, c.want) {
			t.Errorf("%s\nswitches on %v, want %v", c.text, got, c.want)
		}
	}

	// The same repository with another path is another source.
	write(t, manifest, fmt.Sprintf("[[skills]]\nname = 'theirs'\nurl = %q\n", e.origin))
	a, err := Open(e.p)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Catalog.Sources["theirs"]; !ok || len(a.Catalog.Aliases) != 0 {
		t.Errorf("another path keeps the manifest's source: %v", a.Catalog.Aliases)
	}
}

func TestSyncFailsForTheSourcesAProjectSwitchesOn(t *testing.T) {
	e := setup(t)
	nowhere := func(name string) string { return filepath.Join(e.p.Home, "nowhere", name) }
	write(t, e.p.ConfigFile(), fmt.Sprintf("agents = ['claude-code']\n\n"+
		"[[skills]]\nname = 'listed'\nurl = %q\nenabled = false\n\n"+
		"[[skills]]\nname = 'packed'\nurl = %q\nenabled = false\n\n"+
		"[[skills]]\nname = 'unused'\nurl = %q\n\n"+
		"[[packs]]\nname = 'p'\ndescription = 'P'\nskills = ['packed']\nenabled = false\n",
		nowhere("listed"), nowhere("packed"), nowhere("unused")))
	write(t, filepath.Join(e.p.Cwd, paths.ManifestName), fmt.Sprintf("enabled = ['skills:listed', '@p']\n\n"+
		"[[skills]]\nname = 'own'\nurl = %q\n\n"+
		"[[skills]]\nname = 'off'\nurl = %q\nenabled = false\n\n"+
		"[[skills]]\nname = 'acme'\nurl = %q\n",
		nowhere("own"), nowhere("off"), e.origin))
	needed := []string{"listed", "own", "packed"}
	check := func(t *testing.T, report SyncReport, notes []string) {
		t.Helper()
		if len(report.Failed) != len(needed) {
			t.Fatalf("failed: %q", report.Failed)
		}
		for i, name := range needed {
			if !strings.HasPrefix(report.Failed[i], name+" could not be cloned: ") {
				t.Errorf("failed[%d] = %q, want %s", i, report.Failed[i], name)
			}
		}
		if len(report.Notes) != len(notes) {
			t.Fatalf("notes: %q", report.Notes)
		}
		for i, name := range notes {
			if !strings.HasPrefix(report.Notes[i], name+" could not be cloned: ") {
				t.Errorf("notes[%d] = %q, want %s", i, report.Notes[i], name)
			}
		}
		if !isLink(filepath.Join(e.p.Cwd, ".claude", "skills", "alpha")) {
			t.Error("the project's other skills are linked")
		}
	}

	a, err := Open(e.p)
	if err != nil {
		t.Fatal(err)
	}
	scope, _ := a.ProjectScope()
	report, err := a.Sync(scope, SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// The clones the project does not need stay notes.
	check(t, report, []string{"off", "unused"})

	// `skillet sync` in a project syncs the global scope first, which tries
	// every clone; the project's sync still fails for its own.
	if a, err = Open(e.p); err != nil {
		t.Fatal(err)
	}
	global, err := a.Sync(a.Global(), SyncOptions{})
	if err != nil || len(global.Failed) != 0 || len(global.Notes) != 5 {
		t.Fatalf("the global scope notes every failed clone: %q %q %v", global.Failed, global.Notes, err)
	}
	if report, err = a.Sync(scope, SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	check(t, report, nil)
}

func TestSyncNeverUsesTheCloneOfAnotherRepository(t *testing.T) {
	e := setup(t)
	fakeGitHub(t, e)
	url := "https://github.com/acme/other.git"
	write(t, e.p.ConfigFile(), "agents = ['claude-code']\n")
	write(t, filepath.Join(e.p.Cwd, paths.ManifestName), fmt.Sprintf(
		"enabled = ['skills:theirs']\n\n[[skills]]\nname = 'theirs'\nurl = %q\npath = 'skills'\n", url))
	clone := e.p.RepoDir("theirs")
	if err := source.Clone(e.origin, "", clone); err != nil {
		t.Fatal(err)
	}
	want := "theirs could not be cloned: " + clone + " holds a clone of " + e.origin

	a, err := Open(e.p)
	if err != nil {
		t.Fatal(err)
	}
	scope, _ := a.ProjectScope()
	report, err := a.Sync(scope, SyncOptions{})
	if err != nil || !reflect.DeepEqual(report.Failed, []string{want}) {
		t.Fatalf("failed: %q %v", report.Failed, err)
	}
	if isLink(filepath.Join(e.p.Cwd, ".claude", "skills", "alpha")) {
		t.Error("nothing is linked from the clone")
	}
	if originOf(t, clone) != e.origin {
		t.Error("the clone stays as it is")
	}
	if add, err := a.Add(scope, AddRequest{Arg: url}); err == nil {
		t.Errorf("add checks the source in a clone of its own: %+v", add)
	}

	if a, err = Open(e.p); err != nil {
		t.Fatal(err)
	}
	global, err := a.Sync(a.Global(), SyncOptions{})
	if err != nil || len(global.Failed) != 0 || !reflect.DeepEqual(global.Notes, []string{want}) {
		t.Errorf("the global scope notes it: %q %q %v", global.Failed, global.Notes, err)
	}
}

func TestAProjectSourceNamedLikeACatalogSourceInAnotherCaseKeepsOffItsClone(t *testing.T) {
	e := setup(t)
	e.open(t, fmt.Sprintf("agents = ['claude-code']\n\n[[skills]]\nname = 'acme'\nurl = %q\npath = 'skills'\n", e.origin))
	// A case-insensitive file system finds acme's clone for Acme; elsewhere
	// Acme gets a clone of the same repository.
	if _, err := os.Stat(e.p.RepoDir("Acme")); os.IsNotExist(err) {
		if err := source.Clone(e.origin, "", e.p.RepoDir("Acme")); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(e.p.Cwd, paths.ManifestName), fmt.Sprintf(
		"enabled = ['skills:Acme']\n\n[[skills]]\nname = 'Acme'\nurl = %q\npath = 'skills'\n", filepath.Join(e.p.Home, "nowhere", "Acme")))

	a, err := Open(e.p)
	if err != nil {
		t.Fatal(err)
	}
	scope, _ := a.ProjectScope()
	report, err := a.Sync(scope, SyncOptions{})
	if err != nil || len(report.Failed) != 1 || !strings.HasPrefix(report.Failed[0], "Acme could not be cloned: ") {
		t.Fatalf("failed: %q %v", report.Failed, err)
	}
	if isLink(filepath.Join(e.p.Cwd, ".claude", "skills", "alpha")) {
		t.Error("nothing is linked for Acme")
	}
	if got := a.Catalog.Sources["acme"].Skills; !reflect.DeepEqual(got, []string{"alpha", "beta"}) {
		t.Errorf("acme keeps its skills: %q", got)
	}
	if report, err := a.Sync(a.Global(), SyncOptions{Remove: true}); err != nil || len(report.Actions) != 0 {
		t.Errorf("the global scope keeps acme's links: %+v %v", report.Actions, err)
	}
	if originOf(t, e.p.RepoDir("acme")) != e.origin {
		t.Error("acme's clone stays as it is")
	}
}

func TestUpdateLeavesTheCloneOfAnotherSourceAlone(t *testing.T) {
	e := setup(t)
	e.open(t, fmt.Sprintf("agents = ['claude-code']\n\n[[skills]]\nname = 'acme'\nurl = %q\npath = 'skills'\n", e.origin))
	// A case-insensitive file system finds acme's clone for Acme; elsewhere
	// Acme gets a clone of the same repository. Either way the clone belongs
	// to acme, not to the project's source of the same name in another case.
	if _, err := os.Stat(e.p.RepoDir("Acme")); os.IsNotExist(err) {
		if err := source.Clone(e.origin, "", e.p.RepoDir("Acme")); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(e.p.Home, "other")
	write(t, filepath.Join(other, "skills", "alpha", "SKILL.md"), "---\nname: alpha\ndescription: The other alpha\n---\n")
	git(t, other, "init", "-q", "-b", "main")
	git(t, other, "add", "-A")
	git(t, other, "commit", "-q", "-m", "init")
	write(t, filepath.Join(e.p.Cwd, paths.ManifestName), fmt.Sprintf(
		"enabled = ['skills:Acme']\n\n[[skills]]\nname = 'Acme'\nurl = %q\npath = 'skills'\n", other))

	for _, check := range []bool{true, false} {
		a, err := Open(e.p)
		if err != nil {
			t.Fatal(err)
		}
		updates, err := a.Update(check)
		if err != nil {
			t.Fatal(err)
		}
		var refused, owned SourceUpdate
		for _, u := range updates {
			switch u.Source {
			case "Acme":
				refused = u
			case "acme":
				owned = u
			}
		}
		if refused.Err == nil || !strings.Contains(refused.Err.Error(), "holds the clone of acme") {
			t.Errorf("check=%v: Acme: %+v", check, refused)
		}
		if owned.Err != nil {
			t.Errorf("check=%v: acme: %+v", check, owned)
		}
		if got := originOf(t, e.p.RepoDir("acme")); got != e.origin {
			t.Errorf("check=%v: acme's origin: %s", check, got)
		}
	}
}

func TestSyncReportsSkillsMissingFromTheirSource(t *testing.T) {
	e := setup(t)
	e.add(t, true)
	e.app.Catalog.Sources["skills"].Skills = append(e.app.Catalog.Sources["skills"].Skills, "vanished")
	report, err := e.app.Sync(e.app.Global(), SyncOptions{})
	if err != nil || !reflect.DeepEqual(report.Missing, []string{"vanished"}) {
		t.Errorf("got %+v, %v", report, err)
	}
}

func TestUpdate(t *testing.T) {
	e := setup(t)
	e.add(t, true)
	write(t, filepath.Join(e.origin, "skills/alpha/SKILL.md"), "---\nname: alpha\ndescription: Better alpha\n---\n")
	write(t, filepath.Join(e.origin, "README.md"), "hello\n")
	git(t, e.origin, "add", "-A")
	git(t, e.origin, "commit", "-q", "-m", "improve alpha")

	updates, err := e.app.Update(true)
	if err != nil || len(updates) != 1 || !reflect.DeepEqual(updates[0].Changed, []string{"alpha"}) {
		t.Fatalf("check: %+v %v", updates, err)
	}
	if found, _ := e.app.Index.Lookup(e.app.Catalog, "alpha"); found.Description != "The alpha skill" {
		t.Error("a check must not move the clone")
	}

	if _, err := e.app.Update(false); err != nil {
		t.Fatal(err)
	}
	if found, _ := e.app.Index.Lookup(e.app.Catalog, "alpha"); found.Description != "Better alpha" {
		t.Errorf("description after update: %q", found.Description)
	}
	if updates, _ = e.app.Update(true); len(updates[0].Changed) != 0 || updates[0].Other {
		t.Errorf("nothing should be pending: %+v", updates[0])
	}

	// A catalog copied to a fresh machine gets its clones back.
	os.RemoveAll(e.p.RepoDir("skills"))
	updates, _ = e.app.Update(false)
	if !updates[0].Cloned || !isLink(filepath.Join(e.p.Home, ".claude", "skills", "alpha")) {
		t.Errorf("clone not restored: %+v", updates[0])
	}
}

func TestImport(t *testing.T) {
	e := setup(t)
	global := filepath.Join(e.p.Home, ".claude", "skills")
	legacy := filepath.Join(e.p.Home, ".agents", "skills")
	app := filepath.Join(e.p.Home, "Applications", "skill")
	for _, dir := range []string{global, app, filepath.Join(global, "unmanaged"), filepath.Join(legacy, "not-locked")} {
		os.MkdirAll(dir, 0o755)
	}
	// What the `skills` CLI leaves behind: a folder per skill and a link to it.
	for _, name := range []string{"alpha", "beta"} {
		write(t, filepath.Join(legacy, name, "SKILL.md"), "installed copy\n")
		os.Symlink("../../.agents/skills/"+name, filepath.Join(global, name))
	}
	os.Symlink("../../.agents/skills/not-locked", filepath.Join(global, "not-locked"))
	os.Symlink(app, filepath.Join(global, "from-app"))
	lock := fmt.Sprintf(`{"version":3,"skills":{
		"alpha":{"sourceUrl":%q,"skillPath":"skills/alpha/SKILL.md"},
		"beta":{"sourceUrl":%q,"skillPath":"skills/beta/SKILL.md"},
		"lost":{"sourceUrl":%q,"skillPath":"skills/lost/SKILL.md"}}}`, e.origin, e.origin, e.origin)
	write(t, e.app.LegacyLock(), lock)

	dry, err := e.app.Import(e.app.LegacyLock(), true)
	if err != nil || len(dry.Sync.Actions) != 2 {
		t.Fatalf("dry run: %+v %v", dry, err)
	}
	if _, err := os.Stat(e.p.ConfigFile()); !os.IsNotExist(err) {
		t.Fatal("dry run wrote the catalog")
	}
	if data, _ := os.ReadFile(filepath.Join(legacy, "alpha", "SKILL.md")); string(data) != "installed copy\n" {
		t.Fatal("dry run touched an installed folder")
	}

	// The clone left by the dry run is stale by the time of the real import.
	write(t, filepath.Join(e.origin, "skills/alpha/SKILL.md"), "---\nname: alpha\ndescription: Fresh alpha\n---\n")
	git(t, e.origin, "commit", "-qam", "upstream moved on")

	fresh, _ := Open(e.p)
	report, err := fresh.Import(fresh.LegacyLock(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(report.Imported, []string{"alpha", "beta"}) || report.Skipped["lost"] == "" {
		t.Errorf("report: %+v", report)
	}
	for _, name := range []string{"alpha", "beta"} {
		got, _ := os.Readlink(filepath.Join(global, name))
		if want := filepath.Join(e.p.RepoDir("skills"), "skills", name); got != want {
			t.Errorf("~/.claude/skills/%s -> %q, want %s", name, got, want)
		}
		if _, err := os.Lstat(filepath.Join(legacy, name)); !os.IsNotExist(err) {
			t.Errorf("the installed copy of %s must be deleted", name)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(global, "alpha", "SKILL.md")); !strings.Contains(string(data), "Fresh alpha") {
		t.Errorf("content must be fetched, not reused: %q", data)
	}
	if got, _ := os.Readlink(filepath.Join(global, "from-app")); got != app {
		t.Error("foreign link was touched")
	}
	for _, dir := range []string{filepath.Join(global, "unmanaged"), filepath.Join(legacy, "not-locked")} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			t.Errorf("%s was touched", dir)
		}
	}
	if got, _ := os.Readlink(filepath.Join(global, "not-locked")); got != "../../.agents/skills/not-locked" {
		t.Error("the link to a folder that is not in the lock was touched")
	}
	pack := fresh.Catalog.Packs["acme"]
	if pack == nil || pack.Description == "" || !pack.On() {
		t.Errorf("an imported pack is on: %+v", pack)
	}
}

func TestRunEnablesSkillsOnlyWhileTheCommandRuns(t *testing.T) {
	e := setup(t)
	e.add(t, false)
	linkPath := filepath.Join(e.p.Cwd, ".claude", "skills", "alpha")
	code, err := e.app.Run([]string{"alpha"}, []string{"test", "-L", linkPath})
	if err != nil || code != 0 {
		t.Fatalf("the link should exist during the run: %d %v", code, err)
	}
	if isLink(linkPath) {
		t.Error("the link should be gone after the run")
	}
	if _, err := os.Stat(filepath.Join(e.p.Cwd, paths.ManifestName)); !os.IsNotExist(err) {
		t.Error("run must not create a manifest")
	}
}

func TestRunTakesSkillFolders(t *testing.T) {
	e := setup(t)
	e.add(t, false)
	linkPath := filepath.Join(e.p.Cwd, ".claude", "skills", "alpha")
	if code, err := e.app.Run([]string{"skills/skills/al"}, []string{"test", "-L", linkPath}); err != nil || code != 0 {
		t.Fatalf("a folder prefix takes the skills below it: %d %v", code, err)
	}
	if _, err := e.app.Run([]string{"skills/other"}, []string{"true"}); err == nil || !strings.Contains(err.Error(), "skills/other") {
		t.Fatalf("a folder that holds no skill is an error: %v", err)
	}
}

func TestViewGivesEachSkillItsFolder(t *testing.T) {
	e := setup(t)
	e.add(t, false)
	view, err := e.app.View()
	if err != nil || view.Skills["alpha"].Folder != "skills/skills/alpha" {
		t.Fatalf("folder of alpha: %+v %v", view.Skills["alpha"], err)
	}
}

func TestStatus(t *testing.T) {
	e := setup(t)
	global := filepath.Join(e.p.Home, ".claude", "skills")
	state := func(rows []Row, name string) string {
		for _, r := range rows {
			if r.Name == name {
				return r.Agents["claude-code"]
			}
		}
		return "no row"
	}

	e.add(t, false)
	status, err := e.app.Status(e.app.Global(), false)
	if err != nil || state(status.Skills, "alpha") != StateOff || state(status.Skills, "beta") != StateOff ||
		!slices.Equal(status.OffPacks, []string{"acme"}) {
		t.Fatalf("the skills of a pack that is off are off: %+v %v", status, err)
	}
	if label := status.Skills[1].Label; label != "skills/skills/beta" || !slices.Equal(status.Skills[1].Packs, []string{"acme"}) {
		t.Errorf("an off row names the folder inside the clones and its packs: %+v", status.Skills[1])
	}
	if _, err := e.app.Toggle(e.app.Global(), true, false, "alpha"); err != nil {
		t.Fatal(err)
	}
	status, _ = e.app.Status(e.app.Global(), false)
	if state(status.Skills, "alpha") != StateExtra || state(status.Skills, "beta") != StateOff || !slices.Equal(status.OffPacks, []string{"acme"}) {
		t.Errorf("a skill linked while its pack is off is extra, and the pack stays off: %+v", status)
	}

	e.add(t, true)
	if _, err := e.app.Toggle(e.app.Global(), false, false, "beta"); err != nil {
		t.Fatal(err)
	}
	status, _ = e.app.Status(e.app.Global(), false)
	if state(status.Skills, "alpha") != StateOn || state(status.Skills, "beta") != StateDrift {
		t.Errorf("alpha is on, beta is on in the config but not linked: %+v", status.Skills)
	}
	if label := status.Skills[0].Label; label != "skills/skills/alpha" || !slices.Equal(status.Skills[0].Packs, []string{"acme"}) {
		t.Errorf("a row names the folder inside the clones and its packs: %+v", status.Skills[0])
	}
	if isLink(filepath.Join(global, "beta")) {
		t.Error("status changes nothing")
	}
}

func TestStatusOfServersAndUnmanagedEntries(t *testing.T) {
	e := setup(t)
	withServers(t, &e)
	claude := filepath.Join(e.p.Home, ".claude.json")
	write(t, filepath.Join(e.p.Home, ".claude", "skills", "hand", "SKILL.md"), "hand\n")
	os.MkdirAll(filepath.Join(e.p.Home, ".claude", "skills", ".hidden"), 0o755)
	os.MkdirAll(filepath.Join(e.p.Home, ".codex", "skills", "beta"), 0o755)
	write(t, claude, `{"mcpServers": {"mine": {"command": "untouched"}}}`)
	cells := func(rows []Row, name string, unmanaged bool) map[string]string {
		for _, r := range rows {
			if r.Name == name && r.Unmanaged == unmanaged {
				return r.Agents
			}
		}
		return nil
	}
	off := map[string]string{"claude-code": StateOff, "codex": StateOff}

	status, err := e.app.Status(e.app.Global(), false)
	if err != nil || !reflect.DeepEqual(cells(status.MCPs, "simctl", false), off) || !reflect.DeepEqual(cells(status.MCPs, "tavily", false), off) {
		t.Fatalf("the servers of a pack that is off are off: %+v %v", status.MCPs, err)
	}
	if slices.ContainsFunc(slices.Concat(status.Skills, status.MCPs), func(r Row) bool { return r.Unmanaged }) {
		t.Errorf("without asking, status leaves out what skillet does not manage: %+v", status)
	}

	status, err = e.app.Status(e.app.Global(), true)
	if err != nil {
		t.Fatal(err)
	}
	if got := cells(status.Skills, "hand", true); !reflect.DeepEqual(got, map[string]string{"claude-code": StateUnmanaged, "codex": StateAbsent}) {
		t.Errorf("a folder skillet does not manage is unmanaged: %v in %+v", got, status.Skills)
	}
	if got := cells(status.MCPs, "mine", true); !reflect.DeepEqual(got, map[string]string{"claude-code": StateUnmanaged, "codex": StateAbsent}) {
		t.Errorf("an entry skillet does not manage is unmanaged: %v in %+v", got, status.MCPs)
	}
	if !reflect.DeepEqual(cells(status.Skills, "beta", false), off) || cells(status.Skills, "beta", true)["codex"] != StateUnmanaged {
		t.Errorf("a folder named like a catalog skill is a row of its own: %+v", status.Skills)
	}
	for _, r := range status.Skills {
		if r.Unmanaged && (r.Label != r.Name || len(r.Packs) != 0) {
			t.Errorf("an unmanaged row is named by its folder and in no pack: %+v", r)
		}
	}
	if cells(status.Skills, ".hidden", true) != nil {
		t.Error("hidden entries are not listed")
	}
	if _, err := os.Stat(filepath.Join(e.p.Home, ".claude", "skills", "hand")); err != nil || !strings.Contains(read(t, claude), "untouched") {
		t.Error("status changes nothing")
	}
}

func TestStatusListsAnOffRowUnderThePackThatIsOff(t *testing.T) {
	e := setup(t)
	e.add(t, true)
	write(t, filepath.Join(e.p.Cwd, paths.ManifestName), "[[packs]]\nname = 'proj'\ndescription = 'Project'\nenabled = false\nskills = ['beta']\n")
	a, err := Open(e.p)
	if err != nil {
		t.Fatal(err)
	}
	scope, _ := a.ProjectScope()
	status, err := a.Status(scope, false)
	if err != nil || len(status.Skills) != 1 || !slices.Equal(status.OffPacks, []string{"proj"}) {
		t.Fatalf("the project's pack is off: %+v %v", status, err)
	}
	if r := status.Skills[0]; r.Name != "beta" || r.Agents["claude-code"] != StateOff || !slices.Equal(r.Packs, []string{"proj", "acme"}) {
		t.Errorf("the pack that is off comes first, so that the row is listed under it: %+v", r)
	}
}

func TestAgentOf(t *testing.T) {
	for command, want := range map[string]string{
		"claude": "claude-code", "gemini": "gemini-cli", "cursor-agent": "cursor", "codex": "codex",
		"/usr/local/bin/omp": "omp", "vibe": "vibe", "make": "",
	} {
		if got := agentOf(command); got != want {
			t.Errorf("agentOf(%q) = %q, want %q", command, got, want)
		}
	}
}
