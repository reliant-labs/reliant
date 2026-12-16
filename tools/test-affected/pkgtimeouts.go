package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// goTestBudgetsFile declares the Go packages whose test binary needs more
// than the lane's own -timeout, one per line: `<import path> <seconds> <why>`.
// The release gate's test-go step (scripts/release-gate.sh, go_budgets and
// test_go) runs each one it selects alone under its budget; the merge gate's
// Go lane gives each one it selects a step of its own under that -timeout
// (rootGoStepsOf).
const goTestBudgetsFile = "scripts/go-test-budgets.txt"

// budgetSeconds is release-gate.sh go_budgets' `$2 ~ /^[1-9][0-9]*$/`.
var budgetSeconds = regexp.MustCompile(`^[1-9][0-9]*$`)

// parseGoTestBudgets reads goTestBudgetsFile's format exactly as
// release-gate.sh's go_budgets awk does: a blank line or one whose first
// non-blank character is '#' is a comment; otherwise the first field is the
// import path and the second, a positive whole number of seconds; a line
// without one is ignored. The last entry for a path wins, as test_go's
// associative array keeps it.
func parseGoTestBudgets(data []byte) map[string]time.Duration {
	out := map[string]time.Duration{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 || strings.HasPrefix(f[0], "#") || !budgetSeconds.MatchString(f[1]) {
			continue
		}
		var s int64
		if _, err := fmt.Sscan(f[1], &s); err != nil {
			continue
		}
		out[f[0]] = time.Duration(s) * time.Second
	}
	return out
}

// loadPackageTimeouts reads root's goTestBudgetsFile into the -timeout of
// each package of root's module it lists, keyed by the ./relative pattern
// the plan names packages by. A missing file declares none.
func loadPackageTimeouts(root string) (map[string]time.Duration, error) {
	data, err := os.ReadFile(filepath.Join(root, goTestBudgetsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	module, err := moduleOf(root)
	if err != nil {
		return nil, err
	}
	out := map[string]time.Duration{}
	for p, d := range parseGoTestBudgets(data) {
		switch {
		case p == module:
			out["."] = d
		case strings.HasPrefix(p, module+"/"):
			out["./"+strings.TrimPrefix(p, module+"/")] = d
		}
	}
	return out, nil
}

// listModulePackages is `go list -e ./...` in root, as ./relative patterns:
// what a FULL Go lane's `go test ./...` tests, so a budgeted package can be
// taken out of it and run under its own -timeout.
func listModulePackages(ctx context.Context, root string) ([]string, error) {
	module, err := moduleOf(root)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "go", "list", "-e", "-buildvcs=false", "./...")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list ./...: %w\n%s", err, tail(stderr.String(), 20))
	}
	var pkgs []string
	for _, p := range strings.Fields(string(out)) {
		switch {
		case p == module:
			pkgs = append(pkgs, ".")
		case strings.HasPrefix(p, module+"/"):
			pkgs = append(pkgs, "./"+strings.TrimPrefix(p, module+"/"))
		}
	}
	return pkgs, nil
}
