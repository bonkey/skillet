package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/bonkey/skillet/internal/app"
	"github.com/bonkey/skillet/internal/catalog"
	"github.com/bonkey/skillet/internal/gist"
	"github.com/bonkey/skillet/internal/link"
	"github.com/bonkey/skillet/internal/mcp"
	"github.com/bonkey/skillet/internal/paths"
	"github.com/bonkey/skillet/internal/tui"
	"github.com/charmbracelet/lipgloss"
)

// The global flags.
var (
	force   bool
	verbose bool
	agents  []string
)

// version is set by release builds. Other builds report the module version
// from the Go build info.
var version string

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

func main() {
	if err := root().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func open() (*app.App, error) { return openBy(app.Open) }

// openToPull opens the app for `gist pull`, which also replaces a
// config.toml that does not load.
func openToPull() (*app.App, error) {
	return openBy(func(p paths.Paths) (*app.App, error) { return app.OpenToPull(p, gist.GH{}) })
}

func openBy(opener func(paths.Paths) (*app.App, error)) (*app.App, error) {
	p, err := paths.Default()
	if err != nil {
		return nil, err
	}
	a, err := opener(p)
	if err == nil {
		a.Force = force
		for _, name := range agents {
			if _, ok := link.Agents[name]; !ok {
				return nil, fmt.Errorf("unknown agent %q", name)
			}
		}
		if len(agents) > 0 {
			a.UseAgents(agents)
		}
		for _, warning := range a.Warnings {
			fmt.Fprintln(os.Stderr, "warning:", warning)
		}
	}
	return a, err
}

func root() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skillet",
		Short: "A local catalog of agent skills, enabled per scope with symlinks",
		Long: `A local catalog of agent skills, enabled per scope with symlinks.

Without a command, skillet opens the TUI.
In arguments, "@name" is a pack, "mcp:name" is an MCP server, "skills:name"
is a source, and a bare name or "name@source" is a skill. "connector:name" is
a connector of the claude.ai account and "plugin:name@marketplace" a plugin,
which skillet switches on and off for Claude Code.`,
		Version:       buildVersion(),
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !term.IsTerminal(int(os.Stdout.Fd())) {
				return cmd.Help()
			}
			a, err := open()
			if err != nil {
				return err
			}
			return tui.Run(a)
		},
	}
	cmd.PersistentFlags().BoolVar(&force, "force", false,
		"delete files, folders and links that stand where an enabled skill goes, and link the skill")
	cmd.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false, "print every link and config entry, also those that are already right")
	cmd.PersistentFlags().StringSliceVar(&agents, "agents", nil,
		"act on these agents instead of those in the catalog (comma separated)")
	cmd.AddCommand(addCmd(), removeCmd(), editCmd(), importCmd(), toggleCmd(true), toggleCmd(false),
		syncCmd(), statusCmd(), listCmd(), updateCmd(), runCmd(), sourcesCmd(), gistCmd(), mcpCmd())
	return cmd
}

// scopeFlags adds -g/-p and returns a resolver for the chosen scope.
func scopeFlags(cmd *cobra.Command) func(*app.App) (app.Scope, error) {
	project := projectFlag(cmd)
	return func(a *app.App) (app.Scope, error) {
		if *project {
			return a.ProjectScope()
		}
		return a.Global(), nil
	}
}

// projectFlag adds -g/-p and tells whether -p was given.
func projectFlag(cmd *cobra.Command) *bool {
	var global, project bool
	cmd.Flags().BoolVarP(&global, "global", "g", false, "act on the global scope (default)")
	cmd.Flags().BoolVarP(&project, "project", "p", false, "act on the project around the working directory")
	cmd.MarkFlagsMutuallyExclusive("global", "project")
	return &project
}

// tilde shortens paths below the home directory for display.
func tilde(text string) string {
	if home, err := os.UserHomeDir(); err == nil {
		return strings.ReplaceAll(text, home+string(os.PathSeparator), "~/")
	}
	return text
}

// printSync prints the skills and servers that changed, in a table with one
// column per agent, or with --verbose every link and config entry, what was
// already right, and the packs the enabled and disabled skills and servers
// belong to. Problems are always printed in full.
func printSync(a *app.App, report app.SyncReport) {
	if verbose {
		for _, action := range report.Actions {
			fmt.Println(tilde(action.String()))
		}
		for _, action := range report.MCP {
			fmt.Println(tilde(action.String()))
		}
		for _, action := range report.Kept {
			fmt.Println(tilde(action.String()))
		}
		for _, action := range report.KeptMCP {
			fmt.Println(tilde(action.String()))
		}
		for _, action := range slices.Concat(report.Switches, report.KeptSwitches) {
			fmt.Println(tilde(action.String()))
		}
		printMembership(a.Catalog, report)
	} else {
		printTable(a, report)
		printSwitched(report)
	}
	if len(report.Extra) > 0 {
		fmt.Printf("extra    %s: enabled in %s but switched off in its config file; `sync --clean` disables them\n",
			strings.Join(report.Extra, ", "), tilde(report.Scope.String()))
	}
	printProblems(report)
}

// printSwitched prints the connectors and plugins a report switched.
func printSwitched(report app.SyncReport) {
	for _, op := range []string{mcp.OpSwitchOn, mcp.OpSwitchOff} {
		var names []string
		var file string
		for _, action := range report.Switches {
			if action.Op == op {
				names, file = append(names, action.Name), action.File
			}
		}
		if len(names) > 0 {
			fmt.Printf("%-8s %s in %s\n", strings.TrimPrefix(op, "switch-"), strings.Join(names, ", "), tilde(file))
		}
	}
}

// unchanged reports whether a report holds nothing that changed or needs
// attention.
func unchanged(report app.SyncReport) bool {
	return len(report.Actions)+len(report.MCP)+len(report.Switches)+len(report.Missing)+len(report.MissingSecrets)+len(report.Extra) == 0
}

// printGist prints the result of a push of config.toml to its gist.
func printGist(id string, created bool) {
	verb := "updated"
	if created {
		verb = "created"
	}
	fmt.Printf("%s https://gist.github.com/%s\n", verb, id)
}

// printProblems prints the skills missing from their sources, the servers
// without their secrets, and the notes of a report.
func printProblems(report app.SyncReport) {
	for _, name := range report.Missing {
		fmt.Printf("missing  %s is enabled but not found in its source\n", name)
	}
	for _, name := range sortedKeys(report.MissingSecrets) {
		fmt.Printf("missing-secret mcp:%s is left as it is: no value for %s in the 1Password items or in %s\n",
			name, strings.Join(report.MissingSecrets[name], ", "), "secrets.toml")
	}
	for _, note := range append(report.Notes, report.Failed...) {
		fmt.Println("note    ", tilde(note))
	}
}

// mark is one cell of a table.
type mark int

const (
	markNone      mark = iota // the agent has no such directory or config
	markKeep                  // already right
	markAdd                   // linked or written now
	markRepair                // relinked or rewritten
	markRemove                // unlinked or removed; in status: not on the disk
	markConflict              // something in the way
	markExtra                 // on the disk, off in the config
	markUnmanaged             // on the disk, not managed by skillet
	markNA                    // the agent takes no skills, or no MCP servers
)

// glyphs are the cells of the tables: Nerd Font symbols on a terminal,
// letters when the output is piped, so that a program can read them.
var (
	nerdGlyphs  = [...]string{"\uf068", "\uf00c", "\uf067", "\uf021", "\uf00d", "\uf071", "\uf06a", "\uf10c", "\uf05e"}
	asciiGlyphs = [...]string{"-", "ok", "+", "~", "x", "!", "e", "u", "na"}
	syncNames   = [...]string{"absent", "kept", "added", "repaired", "removed", "conflict", "extra", "unmanaged",
		"not supported by the agent"}
	statusNames = [...]string{"absent", "on", "added", "sync repairs", "not on disk; sync enables", "conflict",
		"off in config; sync --clean disables", "not managed by skillet", "not supported by the agent"}
	glyphStyles = [...]lipgloss.Style{
		lipgloss.NewStyle().Faint(true),
		lipgloss.NewStyle().Foreground(lipgloss.Color("2")),
		lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Bold(true),
		lipgloss.NewStyle().Foreground(lipgloss.Color("3")),
		lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true),
		lipgloss.NewStyle().Foreground(lipgloss.Color("3")).Bold(true),
		lipgloss.NewStyle().Foreground(lipgloss.Color("5")),
		lipgloss.NewStyle().Foreground(lipgloss.Color("6")),
		lipgloss.NewStyle().Faint(true),
	}
	styleHeading = lipgloss.NewStyle().Bold(true)
)

func markOf(op string) mark {
	switch op {
	case link.OpKeep, mcp.OpKeep:
		return markKeep
	case link.OpLink, link.OpReplace, mcp.OpAdd:
		return markAdd
	case link.OpRelink, mcp.OpUpdate:
		return markRepair
	case link.OpUnlink, link.OpDelete, mcp.OpRemove, mcp.OpDelete:
		return markRemove
	case link.OpConflict:
		return markConflict
	}
	return markNone
}

func markOfState(state string) mark {
	switch state {
	case app.StateOn:
		return markKeep
	case app.StateDrift:
		return markRemove
	case app.StateRepair:
		return markRepair
	case app.StateConflict:
		return markConflict
	case app.StateExtra:
		return markExtra
	case app.StateUnmanaged:
		return markUnmanaged
	}
	return markNone
}

// shortAgent is the column header of an agent.
func shortAgent(name string) string {
	for _, suffix := range []string{"-code", "-cli"} {
		name = strings.TrimSuffix(name, suffix)
	}
	return strings.TrimPrefix(name, "github-")
}

// table is one table of printTables: a row per skill or server, a column
// per agent, and the packs that are off.
type table struct {
	title  string
	agents []string
	rows   []app.Row
	mark   func(value string) mark
	off    []string
}

func agentsOf(columns [][2]string) []string {
	var names []string
	for _, col := range columns {
		names = append(names, col[0])
	}
	return names
}

// printTable prints the skills and servers that a report changed, one
// table each, with a column per agent that has the directory or config.
func printTable(a *app.App, report app.SyncReport) {
	changed := func(rows []app.Row) []app.Row {
		return slices.DeleteFunc(rows, func(r app.Row) bool {
			for _, op := range r.Agents {
				if m := markOf(op); m != markNone && m != markKeep {
					return false
				}
			}
			return true
		})
	}
	skills, servers := a.Rows(report)
	dirs, files := a.Columns(report.Scope)
	scope := tilde(report.Scope.String())
	printTables([]table{
		{scope + " skills", agentsOf(dirs), changed(skills), markOf, nil},
		{scope + " mcp", agentsOf(files), changed(servers), markOf, nil},
	}, syncNames)
}

// printStatus prints every skill and server of a scope with its state per
// agent in one table, and the packs that are off. A pack lists its skills,
// then its servers, named mcp:name as commands take them. The table has a
// column per agent with a skills directory or an MCP config.
func printStatus(a *app.App, status app.Status) {
	dirs, files := a.Columns(status.Report.Scope)
	var agents []string
	for _, name := range a.Catalog.Agents {
		if slices.Contains(agentsOf(dirs), name) || slices.Contains(agentsOf(files), name) {
			agents = append(agents, name)
		}
	}
	rows := slices.Clone(status.Skills)
	for _, r := range status.MCPs {
		r.Name = catalog.MCPPrefix + r.Name
		rows = append(rows, r)
	}
	printTables([]table{
		{tilde(status.Report.Scope.String()), agents, rows, markOfState, status.OffPacks},
	}, statusNames)
	if len(status.Switches) > 0 {
		fmt.Println(styleHeading.Render("connectors and plugins of Claude Code"))
	}
	for _, s := range status.Switches {
		line := fmt.Sprintf("  %-3s  %s", s.State, s.Name)
		if s.Sync != "" {
			line += "  (sync switches it " + s.Sync + ")"
		}
		fmt.Println(line)
	}
}

// printTables prints tables whose first columns share one width, so that
// their agent columns line up. Rows are grouped by their first pack. The
// packs that are on come first, in name order, then rows in no pack, then
// unmanaged rows, then the packs that are off, in name order. One legend
// follows.
func printTables(tables []table, names [9]string) {
	tables = slices.DeleteFunc(tables, func(t table) bool {
		return len(t.agents) == 0 || len(t.rows)+len(t.off) == 0
	})
	if len(tables) == 0 {
		return
	}
	// A skill whose folder has another name, such as one at the root of its
	// source, is linked by its name, so the label shows that name too.
	label := func(r app.Row) string {
		switch {
		case r.Label == "":
			return r.Name
		case filepath.Base(r.Label) != r.Name:
			return r.Label + " (" + r.Name + ")"
		}
		return r.Label
	}
	width := 0
	for _, t := range tables {
		width = max(width, len(t.title))
		for _, r := range t.rows {
			width = max(width, len(label(r))+2) // rows are indented below their pack
		}
	}
	glyphs := asciiGlyphs
	if term.IsTerminal(int(os.Stdout.Fd())) {
		glyphs = nerdGlyphs
	}
	used := map[mark]bool{}
	for i, t := range tables {
		if i > 0 {
			fmt.Println()
		}
		fmt.Printf("%-*s", width, t.title)
		for _, agent := range t.agents {
			fmt.Printf("  %s", shortAgent(agent))
		}
		fmt.Println()
		groups := map[string][]app.Row{}
		var unmanaged []app.Row
		for _, r := range t.rows {
			switch {
			case r.Unmanaged:
				unmanaged = append(unmanaged, r)
			case len(r.Packs) > 0:
				groups[r.Packs[0]] = append(groups[r.Packs[0]], r)
			default:
				groups[""] = append(groups[""], r)
			}
		}
		on := slices.DeleteFunc(sortedKeys(groups), func(pack string) bool {
			return pack == "" || slices.Contains(t.off, pack)
		})
		for _, pack := range on {
			fmt.Println(styleHeading.Render("@" + pack))
			for _, r := range groups[pack] {
				printRow(r, label(r), width, t, glyphs, used)
			}
		}
		for _, group := range []struct {
			heading string
			rows    []app.Row
		}{{"no pack", groups[""]}, {"unmanaged", unmanaged}} {
			if len(group.rows) > 0 {
				fmt.Println(styleHeading.Render(group.heading))
			}
			for _, r := range group.rows {
				printRow(r, label(r), width, t, glyphs, used)
			}
		}
		for _, pack := range slices.Sorted(slices.Values(t.off)) {
			fmt.Println(glyphStyles[markNone].Render("@" + pack + "  off"))
			for _, r := range groups[pack] {
				printRow(r, label(r), width, t, glyphs, used)
			}
		}
	}
	var legend []string
	for cell := markNone; cell <= markNA; cell++ {
		if used[cell] {
			legend = append(legend, glyphStyles[cell].Render(glyphs[cell])+" "+names[cell])
		}
	}
	if len(legend) > 0 {
		fmt.Println(glyphStyles[markNone].Render(strings.Join(legend, "   ")))
	}
}

func printRow(r app.Row, label string, width int, t table, glyphs [9]string, used map[mark]bool) {
	fmt.Printf("  %-*s", width-2, label)
	for _, agent := range t.agents {
		// A row has no entry for an agent that takes no skills or no MCP
		// servers, whichever the row is.
		cell := markNA
		if value, ok := r.Agents[agent]; ok {
			cell = t.mark(value)
		}
		used[cell] = true
		name, span := shortAgent(agent), lipgloss.Width(glyphs[cell])
		pad := (len(name) - span) / 2
		fmt.Printf("  %*s%s%*s", pad, "", glyphStyles[cell].Render(glyphs[cell]), max(len(name)-pad-span, 0), "")
	}
	fmt.Println()
}

// printMembership prints, per pack, the skills and servers that a report
// finds enabled, enables or disables; those in no pack are listed by their
// own name. In the global scope, the packs with nothing on are listed as off.
func printMembership(cat *catalog.Catalog, report app.SyncReport) {
	kept, on, off := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, action := range report.Actions {
		switch action.Op {
		case link.OpLink, link.OpReplace:
			on[action.Name] = true
		case link.OpUnlink:
			off[action.Name] = true
		}
	}
	for _, action := range report.Kept {
		kept[action.Name] = true
	}
	for _, action := range report.MCP {
		switch action.Op {
		case mcp.OpAdd:
			on[catalog.MCPPrefix+action.Name] = true
		case mcp.OpRemove:
			off[catalog.MCPPrefix+action.Name] = true
		}
	}
	for _, action := range report.KeptMCP {
		kept[catalog.MCPPrefix+action.Name] = true
	}
	scope := tilde(report.Scope.String())
	active := map[string]bool{}
	for _, group := range []struct {
		op    string
		names map[string]bool
	}{{"enabled", kept}, {"enable", on}, {"disable", off}} {
		loose := map[string]bool{}
		for name := range group.names {
			loose[name] = true
		}
		for _, pack := range cat.PackNames() {
			set := catalog.Set{Packs: []string{pack}}
			var members []string
			for _, skill := range cat.Resolve(set) {
				if group.names[skill] {
					members = append(members, skill)
					delete(loose, skill)
				}
			}
			for _, server := range cat.ResolveMCPs(set) {
				if group.names[catalog.MCPPrefix+server] {
					members = append(members, catalog.MCPPrefix+server)
					delete(loose, catalog.MCPPrefix+server)
				}
			}
			if len(members) > 0 {
				sort.Strings(members)
				fmt.Printf("%-8s %s: @%s: %s\n", group.op, scope, pack, strings.Join(members, ", "))
				if group.op != "disable" {
					active[pack] = true
				}
			}
		}
		if len(loose) > 0 {
			fmt.Printf("%-8s %s: %s\n", group.op, scope, strings.Join(sortedKeys(loose), ", "))
		}
	}
	if !report.Scope.Project {
		var idle []string
		for _, pack := range cat.PackNames() {
			if !active[pack] {
				idle = append(idle, "@"+pack)
			}
		}
		if len(idle) > 0 {
			fmt.Printf("%-8s %s: %s\n", "off", scope, strings.Join(idle, ", "))
		}
	}
}

func addCmd() *cobra.Command {
	var skills []string
	var name string
	var syncAfter, toGist bool
	cmd := &cobra.Command{
		Use:   "add <owner/repo|url|path> | add -- <command>...",
		Short: "Put a skill source or an MCP server into the catalog",
		Long: `Put a skill source or an MCP server into the catalog.

A source is written as ` + "`npx skills add`" + ` takes it: owner/repo, owner/repo@skill,
owner/repo/path, a GitHub or GitLab URL, a git URL or a local path, each
with an optional #ref. A git URL such as git@github.com:owner/repo.git is
cloned over SSH; with git_protocol = "ssh" in config.toml or
config.local.toml, GitHub and GitLab sources are too, while the config file
keeps the URL as written. Without --skill the source takes every skill it
offers, also those it gains later. An http(s) URL of a .md file is one
free-standing SKILL.md, named after its skill; adding another URL for that
skill replaces the URL, which is how a pinned version moves on. A local
directory that holds skills but is no git repository is copied into its
clone, and ` + "`skillet update`" + ` copies it again when it changed. A
` + "`skills add`" + ` command may follow --: its --skill and --all count, its other
options are ignored.

A URL that is not a git repository is an MCP server when one answers there.
A URL after -- is read as a URL; any other command after -- that is not
` + "`skills add`" + ` or a directory of skills starts a server, and
` + "`skillet add mcp`" + ` takes a server without checking.
Values of URL parameters that look like secrets move to secrets.toml.

add writes the config file, the project's .skillet.toml with -p and
config.toml otherwise; ` + "`skillet sync`" + ` enables what it added, or --sync right
away. New entries are appended and an existing entry changes only its
"only" list, so the comments and layout of the file stay; a list that holds
comments is left for you to change. --gist then uploads config.toml to its
gist as ` + "`skillet gist push`" + ` does; without a gist it creates a secret one and
writes its id into config.toml, which rewrites the file.

  skillet add bonkey/skills --skill captains-log
  skillet add bonkey/skills --skill pr --sync --gist
  skillet add https://unpkg.com/@pen.dev/cli@0.3.9/SKILL.md
  skillet add -- npx skills add bonkey/skills -g --skill captains-log -y
  skillet add https://mcp.exa.ai/mcp
  skillet add -- npx @mobilenext/mobile-mcp@latest`,
		Args: cobra.ArbitraryArgs,
	}
	scope := scopeFlags(cmd)
	cmd.Flags().StringSliceVarP(&skills, "skill", "s", nil, "take only these skills of the source (comma separated)")
	cmd.Flags().StringVar(&name, "name", "", "name the server instead of guessing it from its command or URL")
	followUps := func(cmd *cobra.Command) {
		cmd.Flags().BoolVar(&syncAfter, "sync", false, "then sync the scope, which enables what was added")
		cmd.Flags().BoolVar(&toGist, "gist", false, "then upload config.toml to its gist, as gist push does")
	}
	followUps(cmd)
	run := func(server bool, scope func(*app.App) (app.Scope, error)) func(*cobra.Command, []string) error {
		return func(cmd *cobra.Command, args []string) error {
			req := app.AddRequest{Skills: skills, Name: name, MCP: server, Sync: syncAfter, Gist: toGist}
			switch dash := cmd.ArgsLenAtDash(); {
			case dash == 0 && len(args) > 0:
				req.Command = args
			case dash < 0 && len(args) == 1:
				req.Arg = args[0]
			default:
				return errors.New("give one source or URL, or a command after --")
			}
			a, err := open()
			if err != nil {
				return err
			}
			s := a.Global()
			if scope != nil {
				if s, err = scope(a); err != nil {
					return err
				}
			}
			report, err := a.Add(s, req)
			for _, entry := range report.Present {
				fmt.Printf("present  %s is in the catalog already\n", entry)
			}
			for _, note := range report.Notes {
				fmt.Println("note    ", tilde(note))
			}
			if len(report.Secrets) > 0 {
				fmt.Printf("secrets  %s: values kept in %s\n", strings.Join(report.Secrets, ", "), tilde(a.Paths.SecretsFile()))
			}
			if len(report.Updated) > 0 {
				fmt.Printf("updated  %s to the new URL in %s\n", strings.Join(report.Updated, ", "), tilde(report.File))
			}
			if len(report.Added) > 0 {
				hint := "; `skillet sync` enables it"
				if syncAfter {
					hint = ""
				}
				fmt.Printf("added    %s to %s%s\n", strings.Join(report.Added, ", "), tilde(report.File), hint)
			}
			if report.Sync != nil {
				printSync(a, *report.Sync)
			}
			if report.Gist != "" {
				printGist(report.Gist, report.GistCreated)
			}
			return err
		}
	}
	cmd.RunE = run(false, scope)
	server := &cobra.Command{
		Use:   "mcp <url> | mcp -- <command>...",
		Short: "Put an MCP server into the catalog, without checking the URL or the command",
		Long: `Put an MCP server into the catalog, without checking the URL or the command.

The server is named after the package its command starts, or after its
host; --name names it otherwise. Values of URL parameters that look like
secrets move to secrets.toml. ` + "`skillet sync`" + `, or --sync right away,
enables it; --gist uploads config.toml to its gist.

  skillet add mcp https://mcp.tavily.com/mcp/?tavilyApiKey=...
  skillet add mcp -- npx @mobilenext/mobile-mcp@latest`,
		Args: cobra.ArbitraryArgs,
		RunE: run(true, nil),
	}
	server.Flags().StringVar(&name, "name", "", "name the server instead of guessing it from its command or URL")
	followUps(server)
	cmd.AddCommand(server)
	return cmd
}

func removeCmd() *cobra.Command {
	var syncAfter, toGist bool
	cmd := &cobra.Command{
		Use:   "remove <skills:source|mcp:server|name|url|owner/repo|path>...",
		Short: "Take a skill source or an MCP server out of the catalog",
		Long: `Take a skill source or an MCP server out of the catalog.

An argument is a source written "skills:<name>", a server written
"mcp:<name>", or the bare name of either. A skill's name stands for its
source when it is the only skill the source takes. A URL, owner/repo or
path stands for the source of that repository. A URL that is no source
stands for the server with that URL, also when the URL is its whole command,
or for the name ` + "`skillet add`" + ` gives it.

remove writes the config file, the project's .skillet.toml with -p and
config.toml otherwise, and keeps its comments and layout. What it removed
stays enabled until ` + "`skillet sync --clean`" + `, or --sync, which disables it
right away. A pack that still names it is reported; ` + "`skillet edit`" + ` takes it
out there. Entries of included gists and of config.local.toml are removed
in those files. --gist then uploads config.toml to its gist as
` + "`skillet gist push`" + ` does; without a gist it creates a secret one and
writes its id into config.toml, which rewrites the file.

  skillet remove skills:skills --sync
  skillet remove bonkey/skills
  skillet remove https://mcp.exa.ai/mcp
  skillet remove mcp:mobile-mcp`,
		Args: cobra.MinimumNArgs(1),
	}
	scope := scopeFlags(cmd)
	cmd.Flags().BoolVar(&syncAfter, "sync", false, "then disable what was removed in the scope")
	cmd.Flags().BoolVar(&toGist, "gist", false, "then upload config.toml to its gist, as gist push does")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		a, err := open()
		if err != nil {
			return err
		}
		s, err := scope(a)
		if err != nil {
			return err
		}
		report, err := a.Remove(s, syncAfter, toGist, args...)
		for _, note := range report.Notes {
			fmt.Println("note    ", tilde(note))
		}
		if report.File != "" {
			hint := "; `skillet sync --clean` disables it"
			if syncAfter {
				hint = ""
			}
			fmt.Printf("removed  %s from %s%s\n", strings.Join(report.Removed, ", "), tilde(report.File), hint)
		}
		if report.Sync != nil {
			printSync(a, *report.Sync)
		}
		if report.Gist != "" {
			printGist(report.Gist, report.GistCreated)
		}
		return err
	}
	return cmd
}

func editCmd() *cobra.Command {
	var syncAfter bool
	cmd := &cobra.Command{
		Use:   "edit",
		Short: "Open the config file in $VISUAL or $EDITOR",
		Long: `Open the config file in $VISUAL or $EDITOR: config.toml, or the project's
.skillet.toml with -p. The file is not read first, so a file that no
longer parses opens too.

` + "`skillet sync`" + ` enables what the file switches on, or --sync right away;
` + "`skillet sync --clean`" + ` disables what it switches off.

  skillet edit --sync
  EDITOR="code --wait" skillet edit -p`,
		Args: cobra.NoArgs,
	}
	project := projectFlag(cmd)
	cmd.Flags().BoolVar(&syncAfter, "sync", false, "then sync the scope, which enables what the file switches on")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		p, err := paths.Default()
		if err != nil {
			return err
		}
		s, err := app.Edit(p, *project)
		if err != nil || !syncAfter {
			return err
		}
		a, err := open()
		if err != nil {
			return err
		}
		report, err := a.Sync(s, app.SyncOptions{})
		printSync(a, report)
		if err == nil && unchanged(report) {
			fmt.Println("nothing to change in", tilde(s.String()))
		}
		return err
	}
	return cmd
}

func importCmd() *cobra.Command {
	var dryRun bool
	var lock string
	cmd := &cobra.Command{
		Use:   "import",
		Short: "Seed the catalog from the lock file of the `skills` npm CLI",
		Long: `Seed the catalog from the lock file of the ` + "`skills`" + ` npm CLI.

Only the definitions (source and skill name) come from the lock. The content
of every source is fetched fresh. Each imported skill's folder in
~/.agents/skills is DELETED; where a configured agent reads that directory, a
link into the fetched clone takes its place. Folders that are not in the lock
stay. The MCP servers in the configs of Claude Code, Codex, Gemini CLI and
omp join the catalog too; values that look like secrets are replaced by ${NAME}
placeholders and kept in secrets.toml. Review with --dry-run first.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := open()
			if err != nil {
				return err
			}
			if lock == "" {
				lock = a.LegacyLock()
			}
			report, err := a.Import(lock, dryRun)
			if err != nil {
				return err
			}
			printSync(a, report.Sync)
			for _, old := range sortedKeys(report.Renamed) {
				fmt.Printf("renamed  %s is called %s in its source; the link named %[1]s stays in place\n", old, report.Renamed[old])
			}
			byReason := map[string][]string{}
			for _, name := range sortedKeys(report.Skipped) {
				byReason[report.Skipped[name]] = append(byReason[report.Skipped[name]], name)
			}
			for _, reason := range sortedKeys(byReason) {
				fmt.Printf("skipped  %s: %s\n", strings.Join(byReason[reason], ", "), tilde(reason))
			}
			verb := "imported"
			if dryRun {
				verb = "would import"
			}
			fmt.Printf("%s %d skills from %d sources in %d packs\n", verb, len(report.Imported), len(a.Catalog.Sources), len(a.Catalog.Packs))
			if len(report.Servers) > 0 {
				fmt.Printf("%s %d servers from the agents' configs: %s\n", verb, len(report.Servers), strings.Join(report.Servers, ", "))
			}
			if len(report.Secrets) > 0 {
				fmt.Printf("secrets  %s: values kept in %s\n", strings.Join(report.Secrets, ", "), tilde(a.Paths.SecretsFile()))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "fetch and report, but write neither the catalog nor any link")
	cmd.Flags().StringVar(&lock, "lock", "", "lock file to read (default ~/.agents/.skill-lock.json)")
	return cmd
}

func toggleCmd(enable bool) *cobra.Command {
	var save, regex bool
	use, short := "disable", "Disable skills, servers, packs and sources in a scope"
	if enable {
		use, short = "enable", "Enable skills, servers, packs and sources in a scope"
	}
	cmd := &cobra.Command{Use: use + " <skill|mcp:server|@pack|skills:source|folder|connector:name|plugin:name@marketplace>...", Short: short, Args: cobra.MinimumNArgs(1),
		Long: short + `.

A name with a "/" is a skill's folder inside the clones, as status prints it,
such as mattpocock-skills/skills/engineering/tdd: it takes the skill in that
folder, or else every skill whose folder starts with it, so
mattpocock-skills/skills/engine takes all of skills/engineering. With
--regex, every argument is a regular expression instead, and takes every skill
whose folder it matches anywhere: 'skills/engineering/(tdd|implement)$'.

A connector or plugin changes in the settings of Claude Code: for every
project, or with -p, which takes plugins only, for this one. List it under
disabled in config.local.toml to keep it off; --save does not take it.

Only links and the agents' MCP entries change. With --save, the "enabled"
flag of the named entries in the scope's config file changes too, so the
next sync keeps the result; without it, what the file switches on comes
back with the next sync. With -p --save, a name that the project's
.skillet.toml does not define goes into its "enabled" list, or out of it.`}
	scope := scopeFlags(cmd)
	cmd.Flags().BoolVarP(&save, "save", "s", false, "also write the flag into the scope's config file")
	cmd.Flags().BoolVarP(&regex, "regex", "r", false, "take every argument as a regular expression over the skills' folders")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		a, err := open()
		if err != nil {
			return err
		}
		s, err := scope(a)
		if err != nil {
			return err
		}
		names := args
		if regex {
			if names, err = byRegex(a, args); err != nil {
				return err
			}
		}
		report, err := a.Toggle(s, enable, save, names...)
		printSync(a, report)
		if err == nil && unchanged(report) {
			fmt.Println("nothing to change in", tilde(s.String()))
		}
		return err
	}
	return cmd
}

// byRegex takes every argument as a regular expression over the skills'
// folders inside the clones and returns the skills they match.
func byRegex(a *app.App, exprs []string) ([]string, error) {
	var names []string
	for _, expr := range exprs {
		skills, err := a.Matching(expr)
		if err != nil {
			return nil, err
		}
		names = append(names, skills...)
	}
	return names, nil
}

func statusCmd() *cobra.Command {
	var asJSON, unmanaged bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show every skill and server with its state per agent (global and the project)",
		Long: `Show every skill and server with its state per agent, and change nothing.

A table per scope has a row per skill, named by its folder inside the
clones, and per server, named mcp:name, grouped by pack, and a column per
agent:

  on         on in the config file and on the disk
  drift      on in the config file but not on the disk; sync enables it
  extra      on the disk but off in the config file; sync --clean disables it
  repair     on, but the link or entry needs rewriting; sync repairs it
  conflict   something skillet does not own stands in the way
  unmanaged  on the disk but not managed by skillet
  absent     the agent does not have it

A cell is n/a where the agent takes no skills, or no MCP servers; --json
leaves that agent out of the row.

Below the table are the plugins in the scope's settings of Claude Code and
the connectors that are off there or listed in config.local.toml, with their
state and what the next sync changes; --json has them under "switches".

Packs are listed by name, those that are on first. A pack switched off in
the config file comes last, is headed "off" and lists its members; one that
is not on the disk is absent for every agent, and "off" in --json.
--unmanaged also lists, under "unmanaged", the skills and servers in the
agents' directories and configs that skillet does not manage: those sync
--purge deletes. --json prints the same as a list of scopes.`,
		Args: cobra.NoArgs,
	}
	scope := scopeFlags(cmd)
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the states as JSON")
	cmd.Flags().BoolVarP(&unmanaged, "unmanaged", "u", false, "also list the skills and servers skillet does not manage")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		a, err := open()
		if err != nil {
			return err
		}
		chosen, err := scope(a)
		if err != nil {
			return err
		}
		scopes := []app.Scope{chosen}
		if !cmd.Flags().Changed("global") && !cmd.Flags().Changed("project") {
			if project, err := a.ProjectScope(); err == nil {
				scopes = append(scopes, project)
			}
		}
		var all []app.Status
		for i, s := range scopes {
			status, err := a.Status(s, unmanaged)
			if err != nil {
				return err
			}
			if asJSON {
				all = append(all, status)
				continue
			}
			if i > 0 {
				fmt.Println()
			}
			printStatus(a, status)
			printProblems(status.Report)
		}
		if asJSON {
			out := json.NewEncoder(os.Stdout)
			out.SetIndent("", "  ")
			return out.Encode(all)
		}
		return nil
	}
	return cmd
}

func syncCmd() *cobra.Command {
	var dryRun, clean, disableAll, purge, disableSkills, disableMCPs bool
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Enable what the config files switch on and repair the links (global and the project)",
		Long: `Enable what the config files switch on and repair the links.

Every entry of config.toml is on unless its "enabled" flag is false; the
project's .skillet.toml switches on its own entries. Sources without a clone
are cloned, every agent directory gets the same links, and a link follows a
skill that moved inside its source. When a source the project switches on
cannot be cloned, or its directory holds a clone of another repository, sync
links the rest and exits with status 1. Connectors and plugins that
config.local.toml lists get the state it lists, and one that it lists no more
is switched on again if skillet had switched it off. What is
enabled although its config file switches it off stays and is reported as
"extra"; --clean disables it.
--disable-skills unlinks every skill skillet manages in the scope and
--disable-mcps removes every server entry it manages, except those of running
sessions; --disable-all is both. The config files stay as they are, so the next
plain sync enables it all again. --purge deletes the skills and servers
skillet does not manage from the agents' directories and configs, so that
they hold the catalog and nothing else. All of them are meant to be tried
with --dry-run first.`,
		Args: cobra.NoArgs,
	}
	scope := scopeFlags(cmd)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "only print what would change")
	cmd.Flags().BoolVar(&clean, "clean", false, "disable what the config file switches off")
	cmd.Flags().BoolVar(&disableSkills, "disable-skills", false, "unlink every skill skillet manages in the scope")
	cmd.Flags().BoolVar(&disableMCPs, "disable-mcps", false, "remove every server entry skillet manages from the agents' configs")
	cmd.Flags().BoolVar(&disableAll, "disable-all", false, "both --disable-skills and --disable-mcps")
	cmd.Flags().BoolVar(&purge, "purge", false, "delete the skills and servers skillet does not manage from the agents")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		a, err := open()
		if err != nil {
			return err
		}
		chosen, err := scope(a)
		if err != nil {
			return err
		}
		if disableMCPs && chosen.Project {
			return errors.New("MCP servers are global: --disable-mcps needs the global scope")
		}
		scopes := []app.Scope{chosen}
		if !cmd.Flags().Changed("global") && !cmd.Flags().Changed("project") {
			if project, err := a.ProjectScope(); err == nil {
				scopes = append(scopes, project)
			}
		}
		verbose = verbose || dryRun
		for _, s := range scopes {
			report, err := a.Sync(s, app.SyncOptions{DryRun: dryRun, Remove: clean, DisableAll: disableAll,
				DisableSkills: disableSkills, DisableMCPs: disableMCPs, Purge: purge})
			// The sources the project needs are the error, not notes.
			failed := report.Failed
			report.Failed = nil
			printSync(a, report)
			if err == nil && len(failed) > 0 {
				err = errors.New(strings.Join(failed, "\n"))
			}
			if err != nil {
				return err
			}
			if unchanged(report) {
				fmt.Println("nothing to change in", tilde(s.String()))
			}
		}
		return nil
	}
	return cmd
}

func listCmd() *cobra.Command {
	var enabledOnly, asJSON, namesOnly bool
	var pack string
	cmd := &cobra.Command{
		Use:   "list [term...]",
		Short: "List or search packs and skills with their descriptions and enabled state",
		Long: `List or search packs and skills with their descriptions and enabled state.

With terms, only skills that match every term are listed. A term is matched,
ignoring case, against the skill's name and description and against the name
and description of its pack, and on its own against the skill's folder inside
the clones, as status prints it. A term may be a regular expression:

  skillet list pull request       # both words
  skillet list 'swift|ios|xcode'  # any of them
  skillet list mattpocock-skills/skills/engine          # part of a folder
  skillet list '^mattpocock-skills/.*/(tdd|triage)$'    # a whole folder
  skillet list --enabled review   # combined with the other filters
  skillet list --names swift      # without descriptions and server commands`,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := open()
			if err != nil {
				return err
			}
			view, err := a.View()
			if err != nil {
				return err
			}
			view = view.Filter(pack, enabledOnly, args)
			if asJSON {
				out := json.NewEncoder(os.Stdout)
				out.SetIndent("", "  ")
				return out.Encode(view)
			}
			printView(view, !namesOnly)
			return nil
		},
	}
	cmd.Flags().BoolVar(&enabledOnly, "enabled", false, "only skills enabled globally or in the project")
	cmd.Flags().StringVar(&pack, "pack", "", "only this pack")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.Flags().BoolVarP(&namesOnly, "names", "n", false, "only states and names, without descriptions and server commands or URLs")
	return cmd
}

func printView(view app.View, descriptions bool) {
	width := 100
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 40 {
		width = w
	}
	if len(view.Packs) == 0 {
		fmt.Println("no skills match")
		return
	}
	fmt.Println("G = enabled globally, P = enabled in this project, ! = no description, ? = missing from its source, or a server without its secrets")
	row := func(flags []byte, name, text string) {
		line := fmt.Sprintf("  %s %s", flags, name)
		if descriptions {
			line = fmt.Sprintf("  %s %-30s %s", flags, name, text)
		}
		if runes := []rune(line); len(runes) > width {
			line = string(runes[:width-1]) + "…"
		}
		fmt.Println(line)
	}
	for _, pack := range view.Packs {
		name, mark := "@"+pack.Name, " "
		if pack.Name == app.NoPack {
			name = "(no pack)"
		} else if strings.TrimSpace(pack.Description) == "" {
			mark = "!"
		}
		if pack.From != "" {
			from := pack.From
			if from != paths.ManifestName {
				from = short(from)
			}
			name += " (" + app.OriginName(from) + ")"
		}
		if descriptions {
			fmt.Printf("\n%s%s  %s\n", mark, name, pack.Description)
		} else {
			fmt.Printf("\n%s%s\n", mark, name)
		}
		for _, skillName := range pack.Skills {
			skill := view.Skills[skillName]
			flags := []byte("-- ")
			if skill.Global {
				flags[0] = 'G'
			}
			if skill.Project {
				flags[1] = 'P'
			}
			if skill.Missing {
				flags[2] = '?'
			} else if skill.Description == "" {
				flags[2] = '!'
			}
			row(flags, skill.Name, skill.Description)
		}
		for _, name := range pack.MCPs {
			server := view.MCPs[name]
			flags := []byte("-  ")
			if server.Global {
				flags[0] = 'G'
			}
			if len(server.MissingSecrets) > 0 {
				flags[2] = '?'
			}
			row(flags, "mcp:"+server.Name, server.Target)
		}
	}
}

func updateCmd() *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Fetch all sources, report changed skills and move the clones forward",
		Long: `Fetch all sources, report changed skills and move the clones forward.

Each clone fetches from its source's url, with the config's git_protocol
applied, and missing clones are created. A clone that belongs to another
source, such as one shared with a source whose name differs only in case,
is left alone.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := open()
			if err != nil {
				return err
			}
			updates, err := a.Update(check)
			printSync(a, a.LastSync)
			failed := 0
			for _, u := range updates {
				switch {
				case u.Err != nil:
					failed++
					fmt.Printf("%s: %v\n", u.Source, u.Err)
				case u.Cloned:
					fmt.Printf("%s: cloned\n", u.Source)
				case len(u.Changed) > 0:
					fmt.Printf("%s: changed: %s\n", u.Source, strings.Join(u.Changed, ", "))
				case u.Other:
					fmt.Printf("%s: new commits, no catalog skill changed\n", u.Source)
				}
			}
			if err != nil {
				return err
			}
			if failed > 0 {
				return fmt.Errorf("%d of %d sources failed", failed, len(updates))
			}
			if check {
				fmt.Println("checked", len(updates), "sources; nothing was changed")
			} else {
				fmt.Println("updated", len(updates), "sources")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "only report, leave the clones as they are")
	return cmd
}

func runCmd() *cobra.Command {
	var regex bool
	cmd := &cobra.Command{
		Use:   "run [skill|mcp:server|@pack|skills:source|folder|connector:name|plugin:name@marketplace]... -- <command> [args...]",
		Short: "Enable skills in the project for as long as a command runs",
		Long: `Enable skills in the project for as long as a command runs.

It takes the names enable takes: a name with a "/" is a skill's folder inside
the clones, as status prints it, or the start of one, and with --regex every
name is a regular expression over those folders. Servers, connectors and
plugins are switched on in the agent's user config, so another session that
starts meanwhile has them too.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dash := cmd.ArgsLenAtDash()
			if dash < 0 || dash == len(args) {
				return errors.New("usage: skillet run [skill|@pack]... -- <command> [args...]")
			}
			a, err := open()
			if err != nil {
				return err
			}
			names := args[:dash]
			if regex {
				if names, err = byRegex(a, names); err != nil {
					return err
				}
			}
			code, err := a.Run(names, args[dash:])
			if err != nil {
				return err
			}
			if code != 0 {
				os.Exit(code)
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&regex, "regex", "r", false, "take every name as a regular expression over the skills' folders")
	return cmd
}

// short abbreviates a commit hash or gist id.
func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func sourcesCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "sources",
		Short: "List sources with the ref they track, the commit their clone is at and their path",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := open()
			if err != nil {
				return err
			}
			if asJSON {
				out := json.NewEncoder(os.Stdout)
				out.SetIndent("", "  ")
				return out.Encode(a.Sources())
			}
			for _, src := range a.Sources() {
				ref, commit := src.Ref, short(src.Commit)
				if catalog.IsSkillFile(src.URL) {
					ref = "(SKILL.md URL)"
				} else if ref == "" {
					ref = "(default branch)"
				}
				if commit == "" {
					commit = "not cloned"
				}
				in := ""
				if src.Path != "" {
					in = " in " + src.Path
				}
				fmt.Printf("%-24s %-24s %-10s %3d skills%s\n", src.Name, ref, commit, src.Skills, in)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func gistCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "gist",
		Short: "Keep the catalog in a gist and include the catalogs of other gists",
		Long: `Keep the catalog in a gist and include the catalogs of other gists.

Gists are reached through the gh CLI. An included gist adds its sources, packs
and enabled skills to yours; your own entries win a name clash, then the
earlier include. Gists may include further gists. Each gist takes part once,
so gists that include each other do no harm.`,
	}
	var fresh, public bool
	push := &cobra.Command{
		Use:   "push",
		Short: "Upload the catalog to its gist, creating a secret gist the first time",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := open()
			if err != nil {
				return err
			}
			id, created, err := a.Push(fresh, public)
			if err != nil {
				return err
			}
			verb := "updated"
			if created {
				verb = "created"
			}
			fmt.Printf("%s https://gist.github.com/%s\n", verb, id)
			return nil
		},
	}
	push.Flags().BoolVar(&fresh, "new", false, "create a new gist even when the catalog already has one")
	push.Flags().BoolVar(&public, "public", false, "make a newly created gist public")

	act := func(opener func() (*app.App, error), fn func(a *app.App, args []string) (string, error), done string) func(*cobra.Command, []string) error {
		return func(cmd *cobra.Command, args []string) error {
			a, err := opener()
			if err != nil {
				return err
			}
			id, err := fn(a, args)
			if err != nil {
				return err
			}
			for _, warning := range a.Warnings {
				fmt.Fprintln(os.Stderr, "warning:", warning)
			}
			printSync(a, a.LastSync)
			fmt.Printf(done+"\n", id)
			return nil
		}
	}
	cmd.AddCommand(push,
		&cobra.Command{
			Use:   "pull [<gist>]",
			Short: "Replace the catalog with the one in a gist; the replaced file is saved as config.toml.bak",
			Long: `Replace the catalog with the one in a gist, by default the gist config.toml names, then
fetch what is missing and sync the global links. The replaced file is saved as config.toml.bak.
A config.toml that does not load is replaced too; the pull still finds the gist it names.`,
			Args: cobra.MaximumNArgs(1),
			RunE: act(openToPull, func(a *app.App, args []string) (string, error) {
				return a.Pull(strings.Join(args, ""))
			}, "pulled gist %s"),
		},
		&cobra.Command{
			Use:   "include <gist>",
			Short: "Merge the catalog of another gist into yours",
			Args:  cobra.ExactArgs(1),
			RunE:  act(open, func(a *app.App, args []string) (string, error) { return a.Include(args[0]) }, "included gist %s"),
		},
		&cobra.Command{
			Use:   "exclude <gist>",
			Short: "Stop including a gist",
			Args:  cobra.ExactArgs(1),
			RunE:  act(open, func(a *app.App, args []string) (string, error) { return a.Exclude(args[0]) }, "excluded gist %s"),
		},
		&cobra.Command{
			Use:   "list",
			Short: "Show the catalog's gist and the included gists",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := open()
				if err != nil {
					return err
				}
				own := a.Local.Gist
				if own == "" {
					own = "(none; `gist push` creates one)"
				}
				fmt.Println("catalog gist:", own)
				depth := map[string]int{"": 0}
				for _, inc := range a.Included {
					depth[inc.ID] = depth[inc.Parent] + 1
					indent := strings.Repeat("  ", depth[inc.ID])
					fmt.Printf("%sincludes %s  %d sources, %d packs\n", indent, inc.ID, len(inc.Catalog.Sources), len(inc.Catalog.Packs))
					for _, id := range inc.Skipped {
						fmt.Printf("%s  skipped %s: already part of the catalog\n", indent, id)
					}
				}
				return nil
			},
		})
	return cmd
}

func mcpCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Manage MCP servers",
		Long: `Manage MCP servers.

Servers are defined under "mcps" in the catalog and belong to packs next to
skills; ` + "`skillet add mcp`" + ` puts one there. Enable and disable them like
skills, written "mcp:<name>":

  skillet enable @ios mcp:tavily
  skillet disable mcp:simctl
  skillet run @ios -- claude

Enabled servers are written into the user configs of the agents listed under
"agents": claude-code, claude-desktop, codex, crush, cursor, gemini-cli, omp,
opencode, vibe, zed; claude-desktop takes local servers only. An existing
entry of the same name is overwritten and managed from then on; entries under
other names stay untouched. Servers exist in the global scope and in "run"
sessions, not in projects.`,
	}
	return cmd
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
