// Copyright (c) 2025 Reliant Labs
package heavyjob

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
)

func TestExpressClassification(t *testing.T) {
	g := &Gate{patterns: parsePatterns(DefaultCommands)}
	nine := strings.Repeat("./internal/a ", 9)
	tests := []struct {
		line    string
		express bool
	}{
		// Scoped: explicit targets, none of them the module.
		{"go test -short ./internal/foo/", true},
		{"go test ./internal/foo/... -run X", true},
		{"go test -run 'TestA|TestB' -count=3 ./internal/foo", true},
		{"go test -count 3 -timeout 5m ./internal/foo/", true},
		{"go test -v ./internal/foo -args ./...", true}, // after -args: the test binary's
		{"go vet ./pkg/a ./pkg/b", true},
		{"go build -o bin/x ./cmd/x", true},
		{"go test github.com/reliant-labs/reliant/internal/foo", true},
		{"golangci-lint run ./internal/cli/", true},
		{"golangci-lint run -c .golangci.yml --timeout 5m ./internal/cli/...", true},
		{"task test:short -- ./internal/x/...", true},
		{"task test -- ./internal/x/ -run TestY", true},
		{"make test-short PKGS=./internal/x", true},
		{`make test-short PKGS="./internal/x ./internal/y"`, true},
		{"npx vitest related src/a.ts src/b.ts", true},
		{"npx vitest run src/foo.test.ts", true},
		{"vitest run --reporter dot src/foo.test.ts", true},
		{"forge lint --scope internal/x", true},
		{"reliant forge lint --quiet --scope internal/x --scope proto/x", true},
		{"forge lint --scope=internal/x", true},
		// Shell lines: every heavy command must be scoped.
		{"cd x && go test ./y", true},
		{"GOFLAGS=-mod=mod go test ./internal/x", true},
		{"env CGO_ENABLED=0 go test -short ./internal/x 2>&1 | tail -20", true},
		{"go test -short ./internal/a && go vet ./internal/a", true},
		{"timeout 300 go test ./internal/a/...", true},
		{"/usr/local/go/bin/go test ./internal/a", true},
		{"cd web && npx vitest run src/foo.test.ts; git status", true},
		{"go test -short ./internal/a && go test ./...", false},
		{"go test ./internal/a; npm ci", false},

		// Bulk: whole module, no targets, or not known to be short.
		{"go test ./...", false},
		// The current directory: the classifier is not given it, and it
		// may be a module root.
		{"go test", false},
		{"go test -short -run X", false},
		{"go vet", false},
		{"go build", false},
		{"go install", false},
		{"go test .", false},
		{"go test ./", false},
		{"cd internal/foo && go test", false},
		{"go test -v -args ./internal/foo", false}, // after -args: not a package
		{"golangci-lint run .", false},
		{"go test ...", false},
		{"go test all", false},
		{"go test std", false},
		{"go build ./...", false},
		{"go vet ./internal/...", false}, // one directory deep: most of a module
		{"go test ../other/...", false},
		{"go test /abs/path/...", false},
		{"go test github.com/x/y/...", false},
		{"go test -coverpkg=./... ./internal/a", false},
		{"go test " + nine, false},   // past maxScopedTargets
		{"golangci-lint run", false}, // lints ./...
		{"golangci-lint run ./...", false},
		{"golangci-lint run --new-from-rev origin/main", false},
		{"task test", false},
		{"task test:short", false},
		{"task test:affected", false},
		{"task test:short -- -run X", false},
		{"task test:integration", false},
		{"make test-short", false},
		{"make test", false},
		{"make build test-short PKGS=./internal/x", false},
		{"make test-short PKGS=./...", false},
		{"npm test", false},
		{"npm ci", false},
		{"npm run build", false},
		{"npm run test -- src/a.test.ts", false},
		{"npx vitest", false},
		{"npx vitest run", false},
		{"vitest run --shard 1/4", false},
		{"docker build -t x .", false},
		{"forge generate", false},
		{"reliant forge generate", false},
		{"forge lint", false},
		{"forge lint --quiet", false},
		{"forge lint --scope .", false},
		{"forge lint --scope", false},
		// Not heavy at all: no lane to speak of.
		{"ls -la", false},
		{"echo go test ./internal/a", false},
	}
	for _, tt := range tests {
		if got := g.Express(Job{Command: tt.line}); got != tt.express {
			t.Errorf("Express(%q) = %v, want %v", tt.line, got, tt.express)
		}
	}

	// A background command is bulk, however narrow: the same line that is
	// express in the foreground, and a chain of scoped commands as a whole.
	for _, job := range []Job{
		{Command: "go test -short ./internal/foo/", Background: true},
		{Command: "go test ./internal/a && go vet ./internal/a; golangci-lint run ./internal/a/", Background: true},
		{Argv: []string{"go", "test", "./internal/a"}, Background: true},
	} {
		if g.Express(job) {
			t.Errorf("background %q took the express lane", job.label())
		}
	}

	// A declared command is bulk: the gate cannot see what it runs.
	if g.Express(Job{Command: "go test ./internal/a", Declared: true}) {
		t.Error("a declared-heavy command took the express lane")
	}
	// Argv runs no shell: its words are classified as they are.
	if !g.Express(Job{Argv: []string{"/usr/bin/go", "test", "./internal/a"}}) {
		t.Error("argv go test of one package is not express")
	}
	if g.Express(Job{Argv: []string{"go", "test", "./..."}}) {
		t.Error("argv go test ./... is express")
	}
	// A configured pattern the classifier does not know is bulk.
	custom := &Gate{patterns: parsePatterns([]string{"cargo build"})}
	if custom.Express(Job{Command: "cargo build -p one"}) {
		t.Error("an unrecognized heavy command took the express lane")
	}
	var nilGate *Gate
	if nilGate.Express(Job{Command: "go test ./internal/a"}) {
		t.Error("a nil gate has no lanes")
	}
}

func TestPrepareSetsTheExpressLane(t *testing.T) {
	dir := t.TempDir()
	g, err := New(Config{Env: []string{"FORGE_SLOTS_DIR=" + dir, "FORGE_HEAVY_SLOTS=3"}, Self: testSelf(t)})
	if err != nil {
		t.Fatal(err)
	}
	lanes := func(env []string) []string {
		var out []string
		for _, kv := range env {
			if strings.HasPrefix(kv, laneEnv+"=") {
				out = append(out, kv)
			}
		}
		return out
	}
	const scoped = "go test -short ./internal/a/"
	const chain = "go test -short ./internal/a/ && go vet ./internal/a/"
	bare := []string{"PATH=/bin"}
	namedBulk := []string{"PATH=/bin", laneEnv + "=bulk"}
	namedExpress := []string{"PATH=/bin", laneEnv + "=express"}
	for _, tt := range []struct {
		line       string
		background bool
		env        []string
		want       []string
	}{
		{scoped, false, bare, []string{laneEnv + "=express"}},
		{scoped, true, bare, nil},
		{chain, true, bare, nil},
		{"go test ./...", false, bare, nil},
		// A lane the command's environment names is kept as it is, in the
		// foreground and in the background.
		{scoped, false, namedBulk, []string{laneEnv + "=bulk"}},
		{"go test ./...", false, namedExpress, []string{laneEnv + "=express"}},
		{scoped, true, namedExpress, []string{laneEnv + "=express"}},
		{chain, true, namedBulk, []string{laneEnv + "=bulk"}},
	} {
		cmd := exec.Command("sh", "-c", tt.line)
		cmd.Env = tt.env
		if heavy, err := g.Prepare(cmd, Job{Command: tt.line, Background: tt.background}); !heavy || err != nil {
			t.Fatalf("%q: Prepare = %v, %v", tt.line, heavy, err)
		}
		if got := lanes(cmd.Env); !slices.Equal(got, tt.want) {
			t.Errorf("%q (background %v) with %q: wrapper lane %q, want %q", tt.line, tt.background, tt.env, got, tt.want)
		}
		// No flag: a wrapper binary that predates lanes must accept the line.
		if slices.ContainsFunc(cmd.Args, func(a string) bool { return strings.Contains(a, "lane") }) {
			t.Errorf("%q: the lane reached the wrapper's flags: %q", tt.line, cmd.Args)
		}
	}
}

// The lane reaches the wrapper, which hands hostslot its own environment, and
// through it the command, so a nested `forge machine slot run` asks for the same lane.
func TestExpressLaneReachesTheCommand(t *testing.T) {
	g, _ := oneSlotGate(t)
	run := func(job Job) string {
		t.Helper()
		c := exec.Command("sh", "-c", "echo LANE=[$"+laneEnv+"]")
		c.Env = testEnv()
		out := &syncBuf{}
		c.Stdout, c.Stderr = out, out
		if heavy, err := g.Prepare(c, job); !heavy || err != nil {
			t.Fatalf("Prepare = %v, %v", heavy, err)
		}
		done := make(chan error, 1)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		go func() { done <- c.Wait() }()
		t.Cleanup(func() {
			_ = c.Process.Kill()
			if t.Failed() {
				t.Logf("output:\n%s", out)
			}
		})
		if err := testkit.Receive(t, "the end of the command", done, testkit.Within(hang)); err != nil {
			t.Fatalf("command failed: %v\n%s", err, out)
		}
		return out.String()
	}
	if out := run(Job{Command: "go test -short ./internal/a/"}); !strings.Contains(out, "LANE=[express]") {
		t.Fatalf("express command's environment:\n%s", out)
	}
	if out := run(Job{Command: "go test ./..."}); !strings.Contains(out, "LANE=[]") {
		t.Fatalf("bulk command's environment:\n%s", out)
	}
}

func TestWaitNoticeNamesTheLane(t *testing.T) {
	for _, lane := range []string{"", "express"} {
		log := &writeLog{}
		n := &waitNotice{w: log, label: "go test ./internal/a", lane: lane}
		if _, err := n.Write([]byte("⏳ forge: waiting\n")); err != nil {
			t.Fatal(err)
		}
		named := strings.Contains(log.writes[0], fmt.Sprintf("(%s lane)", lane))
		if named != (lane != "") || !WaitedFor(log.writes[0]) {
			t.Errorf("lane %q: header %q", lane, log.writes[0])
		}
	}
}

// On a machine whose daemon sets a lane, a command's own request for express
// stands only in the foreground with a short timeout.
func TestHoldLane(t *testing.T) {
	const express, bulk = laneEnv + "=express", laneEnv + "=bulk"
	fg := func(d time.Duration) Job { return Job{Command: "./scripts/build.sh", Timeout: d} }
	bg := Job{Command: "go test ./internal/a", Background: true}
	for _, tt := range []struct {
		name    string
		machine []string
		env     []string
		job     Job
		want    string // the lane variable's last value in the result
		note    string // in the note; "" for no note
	}{
		{"short foreground", []string{bulk}, []string{express}, fg(time.Minute), "express", ""},
		{"at the limit", []string{bulk}, []string{express}, fg(5 * time.Minute), "express", ""},
		{"above the limit", []string{bulk}, []string{express}, fg(5*time.Minute + time.Second), "bulk", "timeout is 5m1s"},
		{"no timeout known", []string{bulk}, []string{express}, fg(0), "bulk", "timeout is 0s"},
		{"background", []string{bulk}, []string{express}, bg, "bulk", "runs in the background"},
		{"the request's value comes after the daemon's", []string{bulk}, []string{bulk, express}, bg, "bulk", "waits in the bulk lane"},
		{"spelled as forge accepts it", []string{laneEnv + "= Bulk "}, []string{laneEnv + "= Express"}, bg, "bulk", "background"},
		{"asks for nothing", []string{bulk}, []string{"PATH=/bin"}, bg, "", ""},
		{"asks for bulk", []string{bulk}, []string{bulk}, bg, "bulk", ""},
		{"the machine sets no lane", nil, []string{express}, bg, "express", ""},
		{"the machine's lane is unknown", []string{laneEnv + "=fast"}, []string{express}, bg, "express", ""},
		{"the machine's lane is express", []string{express}, []string{express}, bg, "express", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g, err := New(Config{Env: append([]string{"FORGE_SLOTS_DIR=" + t.TempDir(), "FORGE_HEAVY_SLOTS=3"}, tt.machine...), Self: testSelf(t)})
			if err != nil {
				t.Fatal(err)
			}
			before := slices.Clone(tt.env)
			env, note := g.HoldLane(tt.env, tt.job)
			if got, _ := lookup(env, laneEnv); strings.ToLower(strings.TrimSpace(got)) != tt.want {
				t.Errorf("lane %q, want %q", got, tt.want)
			}
			if !slices.Equal(tt.env, before) {
				t.Errorf("the caller's environment changed: %q", tt.env)
			}
			if tt.note == "" && note != "" || !strings.Contains(note, tt.note) {
				t.Errorf("note %q, want one with %q", note, tt.note)
			}
			if note != "" && strings.Count(note, "\n") != 1 {
				t.Errorf("the note is not one line: %q", note)
			}
		})
	}
	var nilGate *Gate
	if env, note := nilGate.HoldLane([]string{express}, bg); note != "" || !slices.Equal(env, []string{express}) {
		t.Errorf("a nil gate held the lane: %q, %q", env, note)
	}
}

// A lane written in the command line counts as one in its environment does,
// but for express only when the command is short, on every machine.
func TestHoldLaneReadsTheCommandLine(t *testing.T) {
	const scoped, whole = "go test ./internal/a/", "go test ./..."
	const ask = laneEnv + "=express "
	const export = "export " + laneEnv + "=express"
	const short, long = 5 * time.Minute, 8 * time.Minute
	for _, tt := range []struct {
		name    string
		machine string // the daemon's lane, "" for none
		job     Job
		want    string // the lane the slot wrapper waits in, "" for the default
		noted   bool
	}{
		{"prefix", "bulk", Job{Command: ask + scoped, Timeout: short}, "express", false},
		{"prefix after cd, piped", "bulk", Job{Command: "cd x && " + ask + scoped + " 2>&1 | tail -5", Timeout: short}, "express", false},
		{"env prefix", "bulk", Job{Command: "env " + ask + scoped, Timeout: short}, "express", false},
		{"argv", "bulk", Job{Argv: []string{"env", laneEnv + "=express", "go", "test", "./internal/a"}, Timeout: short}, "express", false},
		{"export before it", "bulk", Job{Command: "cd x && " + export + "; " + scoped, Timeout: short}, "express", false},
		{"export and declared heavy", "bulk", Job{Command: export + "; ./e2e.sh | tail", Declared: true, Timeout: short}, "express", false},
		{"prefix on a declared heavy command", "bulk", Job{Command: ask + "./e2e.sh | tail", Declared: true, Timeout: short}, "express", false},
		{"names nothing", "bulk", Job{Command: scoped, Timeout: short}, "bulk", false},
		{"export after it", "bulk", Job{Command: scoped + "; " + export, Timeout: short}, "bulk", false},
		{"subshell export", "bulk", Job{Command: "(" + export + "; " + scoped + "); " + whole, Timeout: short}, "bulk", false},
		{"subshell assignment", "bulk", Job{Command: "(" + ask + "; " + scoped + "); " + whole, Timeout: short}, "bulk", false},
		{"pipeline left export", "bulk", Job{Command: export + " | cat; " + whole, Timeout: short}, "bulk", false},
		{"pipeline right export", "bulk", Job{Command: "echo x | " + export + "; " + whole, Timeout: short}, "bulk", false},
		{"stderr pipeline export", "bulk", Job{Command: "echo x |& " + export + "; " + whole, Timeout: short}, "bulk", false},
		{"pipeline assignment", "bulk", Job{Command: ask + " | cat; " + whole, Timeout: short}, "bulk", false},
		{"background export", "bulk", Job{Command: export + " & " + whole, Timeout: short}, "bulk", false},
		{"substitution export", "bulk", Job{Command: "echo $(" + export + "); " + whole, Timeout: short}, "bulk", false},
		{"backtick export", "bulk", Job{Command: "echo `" + export + "`; " + whole, Timeout: short}, "bulk", false},
		{"export after or", "bulk", Job{Command: "false || " + export + "; " + scoped, Timeout: short}, "express", false},
		{"only on one of two heavy commands", "bulk", Job{Command: ask + scoped + " && " + whole, Timeout: short}, "bulk", false},
		{"only text", "bulk", Job{Command: "echo '" + ask + "'; " + scoped, Timeout: short}, "bulk", false},
		{"long", "bulk", Job{Command: ask + scoped, Timeout: long}, "bulk", true},
		{"background", "bulk", Job{Command: ask + scoped, Background: true}, "bulk", true},
		{"no machine lane, short", "", Job{Command: ask + whole, Timeout: short}, "express", false},
		{"no machine lane, long", "", Job{Command: ask + whole, Timeout: long}, "bulk", true},
		{"no machine lane, background", "", Job{Command: ask + scoped, Background: true}, "bulk", true},
		{"no machine lane, long but scoped is express anyway", "", Job{Command: ask + scoped, Timeout: long}, "express", false},
		{"asks for bulk", "", Job{Command: laneEnv + "=bulk " + scoped, Timeout: short}, "bulk", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base := []string{"FORGE_SLOTS_DIR=" + t.TempDir(), "FORGE_HEAVY_SLOTS=3"}
			if tt.machine != "" {
				base = append(base, laneEnv+"="+tt.machine)
			}
			g, err := New(Config{Env: base, Self: testSelf(t)})
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", "-c", tt.job.Command)
			var note string
			cmd.Env, note = g.HoldLane(base, tt.job)
			if heavy, err := g.Prepare(cmd, tt.job); !heavy || err != nil {
				t.Fatalf("Prepare = %v, %v", heavy, err)
			}
			if got := normLane(cmd.Env); got != tt.want {
				t.Errorf("wrapper lane %q, want %q", got, tt.want)
			}
			if noted := strings.Contains(note, "waits in the bulk lane"); noted != tt.noted {
				t.Errorf("note %q, want one: %v", note, tt.noted)
			}
		})
	}

	// A light command's line is left to the shell: nothing waits for it.
	g, err := New(Config{Env: []string{"FORGE_SLOTS_DIR=" + t.TempDir(), laneEnv + "=bulk"}, Self: testSelf(t)})
	if err != nil {
		t.Fatal(err)
	}
	if env, note := g.HoldLane(nil, Job{Command: ask + "./light.sh"}); len(env) != 0 || note != "" {
		t.Errorf("a light command got lane %q, note %q", env, note)
	}
}
