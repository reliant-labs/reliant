package cache

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// ---- flagged ----------------------------------------------------------------

func TestExecsGoOverTheModule(t *testing.T) { // want `TestExecsGoOverTheModule execs .go. at cache_test.go:\d+, and Go's test cache cannot see`
	_ = exec.Command("go", "build", "./...").Run()
}

// Slow without Inputs runs, cached, in the full tier.
func TestSlowWithoutInputs(t *testing.T) { // want `execs .forge.`
	testkit.Slow(t, "renders")
	_ = exec.CommandContext(context.Background(), "forge", "env", "render").Run()
}

func TestExecsByVariable(t *testing.T) { // want `execs a command at`
	bin := os.Getenv("TOOL")
	_ = exec.Command(bin, "check").Run()
}

func TestExecsAScript(t *testing.T) { // want `execs .bash.`
	_ = exec.Command("bash", "../../scripts/check.sh").Run()
}

func TestViaHelper(t *testing.T) { // want `calls runTool, which execs .kcl.`
	runTool(t)
}

func TestViaSubtest(t *testing.T) { // want `calls lintRepo, which execs .git.`
	t.Run("lint", lintRepo)
}

func TestHelperInTheCheckout(t *testing.T) { // want `calls gitIn, which execs .git.`
	gitIn(".", "status")
}

func TestDirIsTheRepoRoot(t *testing.T) { // want `execs .bash.`
	cmd := exec.Command("bash", "scripts/check.sh")
	cmd.Dir = filepath.Join("..", "..")
	_ = cmd.Run()
}

// ---- declared ---------------------------------------------------------------

func TestDeclaresInputs(t *testing.T) {
	testkit.DeclareInputs(t, "deploy/**")
	_ = exec.Command("kcl", "run", "deploy").Run()
}

func TestSlowWithInputs(t *testing.T) {
	testkit.Slow(t, "renders", testkit.Inputs("deploy/**"))
	_ = exec.Command("forge", "env", "render").Run()
}

func TestUncached(t *testing.T) {
	testkit.Uncached(t, "asks a running service")
	_ = exec.Command("curl", "http://localhost:8080").Run()
}

func TestHelperDeclares(t *testing.T) {
	declareDeploy(t)
	_ = exec.Command("kcl", "run").Run()
}

// ---- silent -----------------------------------------------------------------

func TestNoExec(t *testing.T) {
	_ = filepath.Join("a", "b")
}

func TestNeverStarted(t *testing.T) {
	cmd := exec.Command("go", "build")
	if cmd.Path == "" {
		t.Fatal("no path")
	}
}

func TestReExecsItself(t *testing.T) {
	_ = exec.Command(os.Args[0], "-test.run=TestHelper").Run()
	exe, _ := os.Executable()
	_ = exec.Command(exe).Run()
}

func TestInATempDir(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("go", "build", "./...")
	cmd.Dir = filepath.Join(dir, "mod")
	_ = cmd.Run()
}

func TestHelperInATempDir(t *testing.T) {
	gitIn(t.TempDir(), "init")
}

func TestGitDashCInATempDir(t *testing.T) {
	root := t.TempDir()
	_ = exec.Command("git", "-C", root, "init").Run()
}

func TestClosureDir(t *testing.T) {
	run := func(dir string, args ...string) {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		_ = cmd.Run()
	}
	run(t.TempDir(), "make")
}

type fixture struct{ repo string }

func TestFixtureFieldDir(t *testing.T) {
	f := newFixture(t)
	cmd := exec.Command("git", "status")
	cmd.Dir = f.repo
	_ = cmd.Run()
}

func newFixture(t *testing.T) *fixture { return &fixture{repo: t.TempDir()} }

func TestPureCommands(t *testing.T) {
	_ = exec.Command("sh", "-c", "exit 3").Run()
	_ = exec.Command("sleep", "1").Run()
	_ = exec.Command("true").Run()
	sleep, _ := exec.LookPath("sleep")
	_ = exec.Command(sleep, "30").Run()
}

var script = "set -e; cat deploy/x.yaml" // built by the test, not a file it names

func TestShellScriptsTheTestHolds(t *testing.T) {
	_ = exec.Command("sh", "-c", script).Run() // the text is in the binary...
	bash, _ := exec.LookPath("bash")
	cmd := exec.Command(bash, "-n") // ...or on stdin
	_ = cmd.Run()
	f := filepath.Join(t.TempDir(), "s.sh")
	_ = exec.Command("sh", f).Run()
}

func TestRunsAContainer(t *testing.T) {
	_ = exec.Command("docker", "run", "--rm", "clickhouse:24").Run()
}

func TestBuildsAnImage(t *testing.T) { // want `execs .docker.`
	_ = exec.Command("docker", "build", ".").Run()
}

func TestRunsATool(t *testing.T) { // want `execs .npx.`
	npx, _ := exec.LookPath("npx")
	_ = exec.Command(npx, "prettier", "--check", ".").Run()
}

// ---- helpers ----------------------------------------------------------------

func runTool(t *testing.T) {
	_ = exec.Command("kcl", "run").Run()
}

func lintRepo(t *testing.T) {
	_ = exec.Command("git", "ls-files").Run()
}

func gitIn(dir string, args ...string) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	_ = cmd.Run()
}

func declareDeploy(t *testing.T) {
	testkit.DeclareInputs(t, "deploy/**")
}
