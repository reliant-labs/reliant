// Copyright (c) 2026 Reliant Labs

package credsandbox

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// machine is a cloud machine's layout in a temp directory: a home with a
// Reliant worktree, a daemon binary directory, and a projects directory with a
// single-repo project and a multi-repo root (not a checkout) holding two.
type machine struct {
	root, home, projects, bin, multi, a, b, single, wt string
}

func newMachine(t *testing.T) machine {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	m := machine{
		root:     root,
		home:     filepath.Join(root, "home"),
		projects: filepath.Join(root, "home", "projects"),
		bin:      filepath.Join(root, "daemon-bin"),
	}
	m.multi = filepath.Join(m.projects, "labs")
	m.a = filepath.Join(m.multi, "a")
	m.b = filepath.Join(m.multi, "b")
	m.single = filepath.Join(m.projects, "solo")
	m.wt = filepath.Join(m.home, ".reliant", "worktrees", "labs", "feature-1")

	mkdir := func(p string) { require.NoError(t, os.MkdirAll(p, 0o755)) }
	write := func(p, s string) {
		mkdir(filepath.Dir(p))
		require.NoError(t, os.WriteFile(p, []byte(s), 0o644))
	}
	for _, repo := range []string{m.a, m.b, m.single} {
		mkdir(filepath.Join(repo, ".git", "hooks"))
		write(filepath.Join(repo, ".git", "config"), "[core]\n")
		write(filepath.Join(repo, "README"), "shared")
	}
	mkdir(filepath.Join(m.multi, ".reliant", "workflows"))
	write(filepath.Join(m.multi, "reliant.md"), "memory")
	write(filepath.Join(m.bin, "reliant"), "#!/bin/sh\n")

	// The Reliant worktree holds a linked worktree of a.
	gitdir := filepath.Join(m.a, ".git", "worktrees", "feature-1")
	write(filepath.Join(gitdir, "commondir"), "../..\n")
	write(filepath.Join(m.wt, "a", ".git"), "gitdir: "+gitdir+"\n")
	write(filepath.Join(m.wt, "a", "README"), "mine")
	return m
}

func (m machine) plan(cwd string, env []string, optIn ...string) Plan {
	return buildPlan(Plan{}, planEnv{
		home: m.home, cwd: cwd, env: env, executable: filepath.Join(m.bin, "reliant"),
		projectsDir: m.projects, daemonBinDir: m.bin, optIn: optIn,
	})
}

func TestPlan_SharedCheckoutsAreReadOnlyFromTheProjectRoot(t *testing.T) {
	m := newMachine(t)
	p := m.plan(m.multi, nil)

	for _, want := range []string{m.a, m.b, m.single, m.bin, filepath.Join(m.bin, "reliant"),
		filepath.Join(m.multi, ".reliant"), filepath.Join(m.multi, "reliant.md"),
		filepath.Join(m.home, ".gitconfig"), filepath.Join(m.home, ".config", "git"),
		filepath.Join(m.home, ".reliant", "mcp.json")} {
		assert.Contains(t, p.ReadOnly, want)
	}
	assert.NotContains(t, p.ReadOnly, m.multi, "a project root that is not a checkout stays the command's to write")
	assert.Empty(t, p.Writable)
	assert.Contains(t, p.Seal, filepath.Join(m.home, ".gitconfig"))
}

func TestPlan_TheCheckoutHoldingTheWorkingDirectoryIsTheCommands(t *testing.T) {
	m := newMachine(t)
	p := m.plan(filepath.Join(m.a, "sub", "dir"), nil)

	assert.NotContains(t, p.ReadOnly, m.a)
	assert.Contains(t, p.ReadOnly, m.b)
	assert.Contains(t, p.ReadOnly, m.single)
}

func TestPlan_AWorktreeWritesItsSharedGitDirectoryButNotItsConfigOrHooks(t *testing.T) {
	m := newMachine(t)
	p := m.plan(filepath.Join(m.wt, "a"), nil)

	assert.Contains(t, p.ReadOnly, m.a, "the main checkout behind the worktree is shared")
	assert.Contains(t, p.Writable, filepath.Join(m.a, ".git"), "git in the worktree writes objects and refs there")
	assert.Contains(t, p.ReadOnly, filepath.Join(m.a, ".git", "config"))
	assert.Contains(t, p.ReadOnly, filepath.Join(m.a, ".git", "hooks"))
	for _, ro := range p.ReadOnly {
		assert.False(t, under(ro, m.wt), "nothing of the command's own worktree is read-only: %s", ro)
	}
}

func TestPlan_OptInUnfreezesOnlySharedCheckouts(t *testing.T) {
	m := newMachine(t)

	p := m.plan(m.multi, nil, m.b)
	assert.NotContains(t, p.ReadOnly, m.b, "an opted-in checkout is the command's own")
	assert.Contains(t, p.ReadOnly, m.a)

	p = m.plan(m.multi, nil, filepath.Join(m.a, "gen"))
	assert.Contains(t, p.ReadOnly, m.a)
	assert.Contains(t, p.Writable, filepath.Join(m.a, "gen"), "a directory inside a shared checkout is a carve-out")

	p = m.plan(m.multi, nil, m.bin, filepath.Join(m.home, ".gitconfig"))
	assert.Contains(t, p.ReadOnly, m.bin, "an opt-in cannot unfreeze the daemon's binary")
	assert.Contains(t, p.ReadOnly, filepath.Join(m.home, ".gitconfig"))
	assert.Empty(t, p.Writable)
	assert.Equal(t, []string{m.bin, filepath.Join(m.home, ".gitconfig")}, p.Rejected, "and the command is refused, naming them")
}

func TestPlan_CredentialHelpersAreReadOnly(t *testing.T) {
	m := newMachine(t)
	require.NoError(t, os.WriteFile(filepath.Join(m.home, ".gitconfig"), []byte(
		"[credential \"https://github.com\"]\n\thelper = !'/opt/helper/reliant' 'auth' 'git-credential'\n"+
			"[credential]\n\thelper = store\n\thelper = \"!/usr/local/bin/gh auth git-credential\"\n"), 0o644))
	p := m.plan(m.multi, []string{`FORGE_CREDENTIAL_HELPER=["/opt/forge-helper","auth"]`})

	assert.Contains(t, p.ReadOnly, "/opt/helper/reliant")
	assert.Contains(t, p.ReadOnly, "/usr/local/bin/gh")
	assert.Contains(t, p.ReadOnly, "/opt/forge-helper")
}

// R2.B9: a helper that is not a path is the program a credentialed git finds
// on PATH: a `!` helper's first word, any other helper as git-credential-<name>.
// Every such candidate on the command's PATH is read-only where it exists, and
// cannot be created where it does not, unless that directory is private to the
// command (then nothing it makes there outlives it).
func TestPlan_CredentialHelpersFoundOnPathAreProtected(t *testing.T) {
	m := newMachine(t)
	tools := filepath.Join(m.a, ".tools", "bin") // the command's own: not overlaid
	gobin := filepath.Join(m.home, "go", "bin")  // private to the command
	for _, d := range []string{tools, gobin} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(tools, "gh"), []byte("#!/bin/sh\n"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(m.home, ".gitconfig"), []byte(
		"[credential]\n\thelper = vault\n\thelper = store\n\thelper = \"!gh auth git-credential\"\n\thelper = ./relative-helper\n"), 0o644))
	env := []string{"HOME=" + m.home, "PATH=" + tools + ":" + gobin + ":/usr/bin:/bin"}

	p := m.plan(m.a, env)
	assert.Contains(t, p.ReadOnly, filepath.Join(tools, "gh"), "a `!` helper found on PATH, in the command's own tools")
	assert.Contains(t, p.Seal, filepath.Join(tools, "git-credential-vault"), "git-credential-<name> cannot be planted there")
	assert.NotContains(t, p.Seal, filepath.Join(tools, "git-credential-store"), "git runs its own credential-store, never one on PATH")
	assert.Contains(t, p.Seal, filepath.Join(m.home, ".bashrc"), "(the home's own seals are unchanged)")
	assert.NotContains(t, p.Seal, filepath.Join(gobin, "git-credential-vault"), "a private PATH directory needs no seal")
	assert.NotContains(t, p.Seal, "/usr/bin/git-credential-vault", "nor the system's")
	var overlaid []string
	for _, o := range p.Overlay {
		overlaid = append(overlaid, o.Path)
	}
	assert.Contains(t, overlaid, gobin)
}

func TestPlan_CachesAndPathDirectoriesArePrivate(t *testing.T) {
	m := newMachine(t)
	gobin := filepath.Join(m.home, "go", "bin")
	env := []string{
		"GOCACHE=/var/cache/w/go-build", "GOMODCACHE=/var/cache/w/go-mod", "XDG_CACHE_HOME=/var/cache/w/xdg",
		"PATH=" + filepath.Join(m.a, ".tools", "bin") + ":" + gobin + ":" + m.bin + ":/usr/local/bin:/usr/bin:/bin",
	}

	p := m.plan(m.a, env)
	byPath := map[string]Overlay{}
	for _, o := range p.Overlay {
		byPath[o.Path] = o
	}
	assert.Equal(t, "GOCACHE", byPath["/var/cache/w/go-build"].Env)
	assert.Equal(t, "GOMODCACHE", byPath["/var/cache/w/go-mod"].Env)
	assert.True(t, byPath["/var/cache/w/xdg/reliant/forge-pinned"].Cache, "the pinned forge a later `reliant forge` runs")
	assert.Contains(t, byPath, "/usr/local/bin")
	assert.True(t, byPath[gobin].Sealed, "a PATH directory under home that is missing is sealed")
	assert.NotContains(t, byPath, "/usr/bin", "the system's own")
	assert.NotContains(t, byPath, filepath.Join(m.a, ".tools", "bin"), "the command's own checkout's tools")
	assert.NotContains(t, byPath, m.bin, "read-only already")
}

// forge's records are private to the command wherever it starts, where the
// daemon's environment puts the ledger, and behind a link.
func TestPlan_ForgesRecordsArePrivate(t *testing.T) {
	m := newMachine(t)
	forgeDir := filepath.Join(m.home, ".forge")
	require.NoError(t, os.MkdirAll(forgeDir, 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(m.home, ".git"), 0o755)) // a dotfiles repository
	disk := filepath.Join(m.root, "disk", "ledger")
	require.NoError(t, os.MkdirAll(disk, 0o700))
	require.NoError(t, os.Symlink(disk, filepath.Join(forgeDir, "ledger")))

	for _, cwd := range []string{m.a, m.home, forgeDir} {
		p := buildPlan(Plan{}, planEnv{home: m.home, cwd: cwd,
			env: []string{"FORGE_LEDGER_HOME=" + filepath.Join(m.a, "mine")}, ledgerHome: "/srv/ledger"})
		var got []string
		for _, o := range p.Overlay {
			if o.Records {
				got = append(got, o.Path)
			}
		}
		assert.ElementsMatch(t, []string{forgeDir, disk, "/srv/ledger"}, got, "started in %s", cwd)
	}

	// A ledger link that names nothing yet: private where it leads.
	require.NoError(t, os.RemoveAll(disk))
	var paths []string
	for _, o := range m.plan(m.a, nil).Overlay {
		paths = append(paths, o.Path)
	}
	assert.Contains(t, paths, disk)

	// ~/.forge itself a link: the link cannot be replaced either.
	require.NoError(t, os.Rename(forgeDir, filepath.Join(m.root, "disk", "forge")))
	require.NoError(t, os.Symlink(filepath.Join(m.root, "disk", "forge"), forgeDir))
	assert.Contains(t, m.plan(m.a, nil).LinkParents, m.home)
}

func TestPlan_RecordHomesAndLinkedProjects(t *testing.T) {
	m := newMachine(t)
	for _, ledger := range []string{filepath.Join(m.home, ".forge", "ledger"), filepath.Join(m.a, "ledger"), filepath.Join(m.b, "ledger")} {
		require.NoError(t, os.MkdirAll(ledger, 0o700))
		target := filepath.Join(m.root, filepath.Base(filepath.Dir(ledger))+"-records")
		require.NoError(t, os.MkdirAll(target, 0o700))
		require.NoError(t, os.Symlink(target, filepath.Join(ledger, "project")))
	}
	p := buildPlan(Plan{}, planEnv{home: m.home, cwd: m.a, daemonCwd: m.b, ledgerHome: "ledger"})
	var paths []string
	for _, o := range p.Overlay {
		if o.Records {
			paths = append(paths, o.Path)
		}
	}
	for _, base := range []string{m.a, m.b, filepath.Join(m.home, ".forge")} {
		assert.Contains(t, paths, filepath.Join(m.root, filepath.Base(base)+"-records"))
	}
	cache := filepath.Join(m.home, ".cache")
	ledger := filepath.Join(cache, "ledger")
	p = buildPlan(Plan{}, planEnv{home: m.home, cwd: m.a, ledgerHome: ledger,
		optIn: []string{ledger, filepath.Join(ledger, "project"), cache}})
	assert.ElementsMatch(t, []string{ledger, filepath.Join(ledger, "project"), cache}, p.Rejected)
	assert.NotContains(t, p.Passthrough, ledger)
}

func TestPlan_GoDefaultsFollowHomeAndGoEnv(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".config", "go"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".config", "go", "env"), []byte("GOMODCACHE=/srv/mod\n"), 0o644))

	got := map[string]string{}
	for _, o := range cacheOverlays(home, nil) {
		if o.Env != "" {
			got[o.Env] = o.Path
		}
	}
	assert.Equal(t, filepath.Join(home, ".cache", "go-build"), got["GOCACHE"])
	assert.Equal(t, "/srv/mod", got["GOMODCACHE"], "go env -w")
	assert.Equal(t, filepath.Join(home, ".cache", "golangci-lint"), got["GOLANGCI_LINT_CACHE"])
}

// The same rule for a run node's writable_checkouts and a workflow's binding
// of an agent shell's (writableFor), but the agent's may name only hand-offs:
// its commands are a model's.
func TestPlan_ABoundAgentShellMayNameOnlyHandOffs(t *testing.T) {
	m := newMachine(t)
	xdg := filepath.Join(m.root, "xdg")
	clone := filepath.Join(xdg, "pr-fix", "a-12-run", "a")
	env := []string{"XDG_CACHE_HOME=" + xdg, "HOME=" + m.home}
	agent := func(optIn ...string) Plan {
		return buildPlan(Plan{}, planEnv{
			home: m.home, cwd: m.multi, env: env, executable: filepath.Join(m.bin, "reliant"),
			projectsDir: m.projects, daemonBinDir: m.bin, optIn: optIn, handOffsOnly: true,
		})
	}

	p := agent(clone)
	assert.Empty(t, p.Rejected)
	assert.Contains(t, p.Passthrough, clone, "its scratch clone is written for real")

	for _, bad := range []string{m.a, filepath.Join(m.a, "gen"), m.bin, filepath.Join(m.bin, "reliant"),
		filepath.Join(m.home, ".gitconfig"), filepath.Join(xdg, "go-build")} {
		p = agent(bad)
		assert.Equal(t, []string{bad}, p.Rejected, "%s", bad)
		if !under(bad, xdg) {
			assert.Contains(t, p.ReadOnly, firstReadOnlyAbove(p.ReadOnly, bad), "%s stays read-only", bad)
		}
	}

	// A run node may name the shared checkout; the agent's binding may not.
	runNode := m.plan(m.multi, env, m.a)
	assert.Empty(t, runNode.Rejected)
	assert.NotContains(t, runNode.ReadOnly, m.a)
}

// firstReadOnlyAbove is the read-only path at or above p, or p.
func firstReadOnlyAbove(ro []string, p string) string {
	for _, r := range ro {
		if under(p, r) {
			return r
		}
	}
	return p
}

func TestPlan_TheDaemonBinaryDirectoryIsReadOnly(t *testing.T) {
	m := newMachine(t)
	p := buildPlan(Plan{}, planEnv{home: m.home, cwd: m.multi, projectsDir: m.projects, daemonBinDir: "/daemon-bin"})
	assert.Contains(t, p.ReadOnly, "/daemon-bin", "the directory and everything in it")
	assert.Equal(t, "/daemon-bin", daemonBinDir, "a cloud machine's daemon binary directory")
}

// The cache roots hold the hand-offs between a workflow's steps: private to a
// credentials-none command, but for what stays real in them.
func TestPlan_CacheRootsArePrivateButForWhatTheCommandOwns(t *testing.T) {
	m := newMachine(t)
	xdg := filepath.Join(m.root, "xdg")
	gate := filepath.Join(xdg, "cp-merge", "gate")
	env := []string{"XDG_CACHE_HOME=" + xdg, "HOME=" + m.home, "GOCACHE=" + filepath.Join(xdg, "go-build")}
	handOff := filepath.Join(xdg, "pr-regen", "stage-1")

	p := m.plan(gate, env, handOff, filepath.Join(xdg, "go-build", "x"), xdg)
	roots := map[string]Overlay{}
	for _, o := range p.Overlay {
		roots[o.Path] = o
	}
	assert.True(t, roots[xdg].Notice, "XDG_CACHE_HOME")
	assert.True(t, roots[filepath.Join(m.home, ".cache")].Notice, "~/.cache")
	assert.Contains(t, p.Passthrough, gate, "its working directory stays real")
	assert.Contains(t, p.Passthrough, handOff, "a hand-off its run node named stays real")
	assert.Contains(t, p.Passthrough, filepath.Join(xdg, "forge", "slots"), "the heavy-slot locks every command queues on")
	assert.NotContains(t, p.Passthrough, filepath.Join(xdg, "go-build", "x"), "an opt-in cannot make a tool cache real")
	assert.NotContains(t, p.Passthrough, xdg, "nor a whole cache root")

	// Started in its home, a command still does not own ~/.cache.
	p = m.plan(m.home, []string{"HOME=" + m.home})
	var paths []string
	for _, o := range p.Overlay {
		paths = append(paths, o.Path)
	}
	assert.Contains(t, paths, filepath.Join(m.home, ".cache"))
}

func TestDefaultPlan_ForgesConfigIsReadOnlyAndItsCredentialsHidden(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("FORGE_HOME", "")
	p := DefaultPlan()
	forge := filepath.Join(home, ".config", "forge")
	assert.Contains(t, p.ReadOnly, forge, "storage.json decides what a later forge deletes")
	assert.Contains(t, p.Seal, forge)
	assert.Contains(t, p.Hide, filepath.Join(forge, "credentials.json"))
	assert.Contains(t, p.Hide, filepath.Join(home, ".reliant", "forge-token-cache.json"), "the token cache is hidden, not read-only")
}

// R6.B2: Go's env file and git's config are protected where the go command
// and git find them, the same path goEnvFile reads.
func TestPlan_GoAndGitConfigUnderXDGConfigHomeAreProtected(t *testing.T) {
	m := newMachine(t)
	xdg := filepath.Join(m.root, "elsewhere", "config")
	p := m.plan(m.multi, []string{"XDG_CONFIG_HOME=" + xdg})
	for _, want := range []string{filepath.Join(xdg, "go", "env"), filepath.Join(xdg, "git")} {
		assert.Contains(t, p.ReadOnly, want)
		assert.Contains(t, p.Seal, want)
	}
	assert.Equal(t, filepath.Join(xdg, "go", "env"), goEnvPath(m.home, []string{"XDG_CONFIG_HOME=" + xdg}))
	assert.Equal(t, "/x/env", goEnvPath(m.home, []string{"XDG_CONFIG_HOME=" + xdg, "GOENV=/x/env"}), "GOENV wins")
	assert.Equal(t, "", goEnvPath(m.home, []string{"GOENV=off"}))
	assert.Equal(t, filepath.Join(m.home, ".config", "go", "env"), goEnvPath(m.home, nil))
}

func TestFirstWord(t *testing.T) {
	assert.Equal(t, "/daemon-bin/reliant", firstWord(`'/daemon-bin/reliant' 'auth'`))
	assert.Equal(t, "/usr/bin/gh", firstWord(`/usr/bin/gh auth git-credential`))
	assert.Equal(t, "store", firstWord("store"))
	assert.Equal(t, "", firstWord(`'unterminated`))
}

// R9.B1: an absent absolute credential helper inside a cache root is sealed
// when a hand-off its run node named makes that directory real, and when it
// is in a carve-out of a read-only checkout; a private one needs no seal.
// A helper that would be created inside a hand-off or a writable carve-out is
// plantable there, and sealing would lose the command's declared output: a
// conflict, which Wrap refuses. A builtin helper's name is never looked up on
// PATH, so a directory on PATH that is a hand-off conflicts with nothing.
func TestPlan_AnAbsentHelperInAHandOffIsAConflict(t *testing.T) {
	m := newMachine(t)
	xdg := filepath.Join(m.root, "xdg")
	out := filepath.Join(xdg, "pipeline", "out")
	private := filepath.Join(xdg, "pipeline", "private", "helper")
	inHandOff := filepath.Join(out, "helper")
	inCarveOut := filepath.Join(m.a, "tools", "helper")
	require.NoError(t, os.MkdirAll(m.home, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(m.home, ".gitconfig"), []byte(
		"[credential]\n\thelper = "+inHandOff+"\n\thelper = "+private+"\n\thelper = "+inCarveOut+"\n"), 0o644))
	env := []string{"XDG_CACHE_HOME=" + xdg, "HOME=" + m.home}

	p := m.plan(m.multi, env, out, filepath.Join(m.a, "tools"))
	assert.Contains(t, p.Passthrough, out)
	assert.ElementsMatch(t, []string{inHandOff, inCarveOut}, p.Conflicts,
		"the hand-off and a writable carve-out of a read-only checkout are real and declared written: a helper there conflicts")
	for _, c := range []string{inHandOff, inCarveOut, private} {
		assert.NotContains(t, p.Seal, c, "sealing %s would lose the directory's writes, or is not needed", c)
	}

	// R12.B1: the declared output is the command's own already, because it
	// starts there or it is inside its own checkout: still declared written,
	// so a helper there conflicts rather than being sealed.
	p = m.plan(out, env, out)
	assert.Contains(t, p.Conflicts, inHandOff, "a declared output the command starts in is still declared: a helper there conflicts")
	assert.NotContains(t, p.Seal, inHandOff)

	ownOut := filepath.Join(m.wt, "a", "out")
	inOwn := filepath.Join(ownOut, "helper")
	require.NoError(t, os.WriteFile(filepath.Join(m.home, ".gitconfig"), []byte(
		"[credential]\n\thelper = "+inOwn+"\n"), 0o644))
	p = m.plan(filepath.Join(m.wt, "a"), env, ownOut)
	assert.Contains(t, p.Conflicts, inOwn, "a declared output inside the command's own checkout is still declared: a helper there conflicts")
	assert.NotContains(t, p.Seal, inOwn)
}

// followLinks names every link on the way to a path by the link's own path: a
// linked directory, the last component, and a chain of links.
func TestFollowLinks(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	real := filepath.Join(root, "real")
	require.NoError(t, os.MkdirAll(filepath.Join(real, "bin"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(real, "bin", "tool"), nil, 0o755))
	require.NoError(t, os.Symlink("real", filepath.Join(root, "dirlink")))
	require.NoError(t, os.Symlink(filepath.Join(root, "dirlink", "bin", "tool"), filepath.Join(root, "hop1")))
	require.NoError(t, os.Symlink("hop1", filepath.Join(root, "hop2")))

	require.NoError(t, os.Symlink(filepath.Join("absent", "dir"), filepath.Join(root, "dangling")))

	for _, c := range []struct {
		path    string
		links   []string
		missing string
	}{
		{path: filepath.Join(real, "bin", "tool")},
		{path: filepath.Join(root, "dirlink", "bin", "tool"), links: []string{filepath.Join(root, "dirlink")}},
		{path: filepath.Join(root, "hop2"), links: []string{filepath.Join(root, "hop2"), filepath.Join(root, "hop1"), filepath.Join(root, "dirlink")}},
		{path: filepath.Join(root, "missing", "x"), missing: filepath.Join(root, "missing", "x")},
		{path: filepath.Join(root, "dangling", "x"), links: []string{filepath.Join(root, "dangling")}, missing: filepath.Join(root, "absent", "dir", "x")},
	} {
		links, missing := followLinks(c.path)
		assert.Equal(t, c.links, links, c.path)
		assert.Equal(t, c.missing, missing, c.path)
	}
}

func TestDedupeOverlays_AToolDirectoryOnPathStaysReported(t *testing.T) {
	out := dedupeOverlays([]Overlay{{Path: "/h/.local/bin", Sealed: true}, {Path: "/h/.local/bin", Cache: true, Tool: true}})
	require.Len(t, out, 1)
	assert.True(t, out[0].Tool)
}

// `helper = store` runs git's own credential-store: a git-credential-store on
// PATH is never run, so it is no candidate. A helper git does not have is
// looked up on PATH, so each PATH directory is a candidate.
func TestCredentialHelpers_ABuiltinHelperIsNotLookedUpOnPath(t *testing.T) {
	home := t.TempDir()
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(home, ".gitconfig"),
		[]byte("[credential]\n\thelper = store\n\thelper = cache --timeout 60\n\thelper = vault\n"), 0o644))
	_, absent, _ := credentialHelpers(home, []string{"PATH=" + bin})
	assert.Equal(t, []string{filepath.Join(bin, "git-credential-vault")}, absent)
}

// R13.B1: a credentialed git reads the files its config includes, and runs the
// helpers they name. Both are protected as the directly named ones are: an
// included file and its helper outside home, PATH and the checkouts are
// read-only, an absent one (an includeIf's, relative to its includer) is
// sealed, and an include cycle ends.
func TestPlan_GitConfigIncludesAndTheirHelpersAreProtected(t *testing.T) {
	m := newMachine(t)
	srv := filepath.Join(m.root, "srv")
	conf := filepath.Join(srv, "config", "credentials.conf")
	helper := filepath.Join(srv, "helpers", "auth")
	nested := filepath.Join(srv, "config", "nested.conf")
	nestedHelper := filepath.Join(srv, "helpers", "nested")
	absentConf := filepath.Join(srv, "config", "work.conf")
	for _, d := range []string{filepath.Dir(conf), filepath.Dir(helper)} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	require.NoError(t, os.WriteFile(helper, []byte("#!/bin/sh\n"), 0o755))
	require.NoError(t, os.WriteFile(conf, []byte(
		"[credential]\n\thelper = "+helper+"\n[includeIf \"gitdir:~/work/\"]\n\tpath = work.conf\n[include]\n\tpath = nested.conf\n"), 0o644))
	require.NoError(t, os.WriteFile(nested, []byte(
		"[include]\n\tpath = "+conf+"\n[credential]\n\thelper = \"!"+nestedHelper+" get\"\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(m.home, ".gitconfig"), []byte(
		"[user]\n\tname = x\n[include]\n\tpath = "+conf+"\n"), 0o644))

	p := m.plan(m.multi, nil)
	for _, ro := range []string{conf, helper, nested, absentConf, nestedHelper} {
		assert.Contains(t, p.ReadOnly, ro, "what an included config is or names is read-only")
	}
	assert.Contains(t, p.Seal, absentConf, "an absent included config is sealed where git would read it")
	assert.Contains(t, p.Seal, nestedHelper, "an absent helper an included config names is sealed")
	assert.NotContains(t, p.Seal, conf)
	assert.NotContains(t, p.Seal, helper)
}

// B1 (R13.B1): an include path with a trailing comment, quotes or escapes
// protects the file git reads, not the raw text, and so the helper it names.
func TestPlan_CommentedAndEscapedIncludesProtectWhatGitReads(t *testing.T) {
	m := newMachine(t)
	srv := filepath.Join(m.root, "srv")
	conf := filepath.Join(srv, "config", "credentials.conf")
	quoted := filepath.Join(srv, "config", "my creds.conf")
	helper := filepath.Join(srv, "helpers", "auth")
	quotedHelper := filepath.Join(srv, "helpers", "quoted")
	for _, d := range []string{filepath.Dir(conf), filepath.Dir(helper)} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	require.NoError(t, os.WriteFile(helper, []byte("#!/bin/sh\n"), 0o755))
	require.NoError(t, os.WriteFile(quotedHelper, []byte("#!/bin/sh\n"), 0o755))
	require.NoError(t, os.WriteFile(conf, []byte(
		"[credential]\n\thelper = "+helper+" # the shared one\n"), 0o644))
	require.NoError(t, os.WriteFile(quoted, []byte(
		"[credential]\n\thelper = \"!"+quotedHelper+" get\" ; quoted\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(m.home, ".gitconfig"), []byte(
		"[include]\n\tpath = "+conf+" # shared credentials\n"+
			"[include]\n\tpath = \""+filepath.Join(srv, "con\\\nfig", "my creds.conf")+"\"\n"), 0o644))

	p := m.plan(m.multi, nil)
	for _, ro := range []string{conf, helper, quoted, quotedHelper} {
		assert.Contains(t, p.ReadOnly, ro, "the file git reads, and its helper, are read-only")
	}
	for _, s := range p.Seal {
		assert.NotContains(t, s, "#", "a comment is no part of a path")
		assert.NotContains(t, s, "\"", "a quote is no part of a path")
	}
}

// R16.B1: a git config file git reads directly is protected as an included
// one is: ~/.config/git/config and $XDG_CONFIG_HOME/git/config linked to a
// file outside every protected root are read-only (at their targets, which
// makeReadOnly resolves), not only the directories holding the links.
func TestPlan_DirectlyReadGitConfigFilesAreReadOnly(t *testing.T) {
	m := newMachine(t)
	srv := filepath.Join(m.root, "srv", "config")
	xdg := filepath.Join(m.root, "xdg")
	require.NoError(t, os.MkdirAll(srv, 0o755))
	for _, d := range []string{filepath.Join(m.home, ".config", "git"), filepath.Join(xdg, "git")} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	homeTarget := filepath.Join(srv, "home.conf")
	xdgTarget := filepath.Join(srv, "xdg.conf")
	for _, f := range []string{homeTarget, xdgTarget} {
		require.NoError(t, os.WriteFile(f, []byte("[user]\n\tname = trusted\n"), 0o644))
	}
	homeConfig := filepath.Join(m.home, ".config", "git", "config")
	xdgConfig := filepath.Join(xdg, "git", "config")
	require.NoError(t, os.Symlink(homeTarget, homeConfig))
	require.NoError(t, os.Symlink(xdgTarget, xdgConfig))

	p := m.plan(m.multi, []string{"XDG_CONFIG_HOME=" + xdg})
	for _, ro := range []string{homeConfig, xdgConfig} {
		assert.Contains(t, p.ReadOnly, ro, "a config git reads directly is read-only, through its link")
	}
	assert.NotContains(t, p.LinkParents, filepath.Dir(homeConfig), "the link's directory is already read-only")
}

func TestCredentialHelpers_IncludesFollowGitsPathRules(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, "inc"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".gitconfig"),
		[]byte("[include]\n\tpath = ~/inc/a.conf\n[includeIf \"onbranch:main\"]\n\tpath = inc/b.conf\n[core]\n\tpath = /not/an/include\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(home, "inc", "a.conf"),
		[]byte("[credential]\n\thelper = /opt/a-helper\n"), 0o644))
	present, _, absentPath := credentialHelpers(home, nil)
	assert.Contains(t, present, filepath.Join(home, "inc", "a.conf"), "~/ is the home")
	assert.Contains(t, absentPath, filepath.Join(home, "inc", "b.conf"), "a relative include is relative to its includer")
	assert.Contains(t, absentPath, "/opt/a-helper", "an included file's helper")
	assert.NotContains(t, absentPath, "/not/an/include", "a path key outside include sections is no include")
}

// The pnpm stores a later install links from are private, wherever pnpm finds
// them: the one the environment names and its default.
func TestPlan_PnpmStoresArePrivate(t *testing.T) {
	home := t.TempDir()
	cases := []struct {
		name string
		env  []string
		want []string
	}{
		{"the default", nil, []string{filepath.Join(home, ".local/share/pnpm/store")}},
		{"a named store and the default", []string{"npm_config_store_dir=/srv/pnpm"},
			[]string{"/srv/pnpm", filepath.Join(home, ".local/share/pnpm/store")}},
		{"pnpm's variable first", []string{"pnpm_config_store_dir=/srv/a", "npm_config_store_dir=/srv/b", "XDG_DATA_HOME=/data"},
			[]string{"/srv/a", "/data/pnpm/store"}},
		{"PNPM_HOME before XDG_DATA_HOME", []string{"PNPM_HOME=/pnpm", "XDG_DATA_HOME=/data"}, []string{"/pnpm/store"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			caches := map[string]Overlay{}
			for _, o := range cacheOverlays(home, c.env) {
				caches[o.Path] = o
			}
			for _, w := range c.want {
				assert.True(t, caches[w].Cache, "%s is private, and made by the daemon when missing", w)
			}
			assert.NotContains(t, caches, "/srv/b")
		})
	}
}

// A command started in a group chat's folder owns the checkouts its links
// point to, as it would had it started in each; the other checkouts of the
// machine stay shared, and so do the checkouts of another chat's folder.
func TestPlan_AGroupChatsFolderOwnsTheCheckoutsItLinks(t *testing.T) {
	m := newMachine(t)
	folders := filepath.Join(m.home, ".reliant", "group-workspaces")
	mine, other := filepath.Join(folders, "chat-1"), filepath.Join(folders, "chat-2")
	for _, d := range []string{mine, other} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	require.NoError(t, os.Symlink(m.multi, filepath.Join(mine, "labs")))
	require.NoError(t, os.Symlink(m.single, filepath.Join(other, "solo")))

	p := m.plan(mine, nil)
	assert.NotContains(t, p.ReadOnly, m.a)
	assert.NotContains(t, p.ReadOnly, m.b)
	assert.Contains(t, p.ReadOnly, m.single, "another chat's folder's checkout is not this command's")

	// Started through a link, a command is in the checkout the link points
	// to (its real path), and owns that one, as before.
	p = m.plan(filepath.Join(mine, "labs", "a"), nil)
	assert.NotContains(t, p.ReadOnly, m.a)
	assert.Contains(t, p.ReadOnly, m.b)
}
