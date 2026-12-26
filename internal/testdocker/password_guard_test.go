package testdocker

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

var (
	// An env assignment that gives a container its password or root token: the
	// value written into it, or the variable appended to it.
	passwordEnv = regexp.MustCompile(`"[A-Z0-9_]*(?:PASSWORD|ROOT_TOKEN_ID)=(?:([^"]+)"|"\s*\+\s*(\w+))`)
	// What starts a container that outlives the statement starting it.
	startsContainer = regexp.MustCompile(detachedRun.String() + `|\bComposeLabels\(`)
)

// TestTestContainersHaveOwnPasswords keeps the containers forge's tests start
// on a password made for that run (crypto/rand's Text), as pkg/pgtest does.
//
// It reads the files TestTestContainersCarryOwnerLabels reads, as text. So it
// does not see a password from another file, or one a compose file falls back
// to when the test sets none.
func TestTestContainersHaveOwnPasswords(t *testing.T) {
	var found []string
	eachTestFile(t, func(rel, src string) { found = append(found, fixedPasswords(rel, src)...) })
	sort.Strings(found)
	if len(found) > 0 {
		t.Errorf("these tests start a container with a fixed password:\n\n  %s\n\n"+
			"Make one per run with crypto/rand's Text() and hand it to the container and to its client.",
			strings.Join(found, "\n  "))
	}
}

// fixedPasswords is the passwords a container-starting file writes down, as
// "file:line: what".
func fixedPasswords(file, src string) []string {
	if !startsContainer.MatchString(src) {
		return nil
	}
	var out []string
	for _, m := range passwordEnv.FindAllStringSubmatchIndex(src, -1) {
		what := "a password in the container's env"
		if m[4] >= 0 {
			name := src[m[4]:m[5]]
			if madeForRun(name, src[:m[0]], src[m[1]:]) {
				continue
			}
			what = name + " is not made by rand.Text()"
		}
		out = append(out, file+":"+itoa(int64(strings.Count(src[:m[0]], "\n")+1))+": "+what)
	}
	return out
}

// madeForRun reports whether name is assigned rand.Text(): by the last
// assignment before its use, or else the first one after it (a package
// variable). A name the file never assigns, such as a parameter, passes.
func madeForRun(name, before, after string) bool {
	assign := regexp.MustCompile(`(?m)^\s*(?:(?:var|const)\s+)?(?:\w+,\s*)*` + name + `(?:,\s*\w+)*(?:\s+string)?\s*:?=.*$`)
	if all := assign.FindAllString(before, -1); len(all) > 0 {
		return strings.Contains(all[len(all)-1], "rand.Text()")
	}
	first := assign.FindString(after)
	return first == "" || strings.Contains(first, "rand.Text()")
}

func TestFixedPasswords(t *testing.T) {
	const run = `docker("run", "-d", "-e", `
	for _, c := range []struct {
		name, src string
		want      int
	}{
		{"written into the env", run + `"POSTGRES_PASSWORD=pw", img)`, 1},
		{"root token", run + `"BAO_DEV_ROOT_TOKEN_ID=root", img)`, 1},
		{"constant", "const pw = \"x\"\n" + run + `"POSTGRES_PASSWORD="+pw, img)`, 1},
		{"variable", "pw := \"x\"\n" + run + `"POSTGRES_PASSWORD="+pw, img)`, 1},
		{"one of several", "n, pw := f(), \"x\"\n" + run + `"POSTGRES_PASSWORD="+pw, img)`, 1},
		{"package variable below", run + "\"POSTGRES_PASSWORD=\"+pw, img)\nvar pw = \"x\"", 1},
		{"same name elsewhere", "pw := rand.Text()\n" + run + "\"POSTGRES_PASSWORD=\"+pw, img)\npw := \"x\"", 0},
		{"parameter", "func start(pw string) {\n" + run + `"POSTGRES_PASSWORD="+pw, img)`, 0},
		{"made for the run", "pw := rand.Text()\n" + run + `"POSTGRES_PASSWORD="+pw, img)`, 0},
		{"compose", `ComposeLabels(t, "x", "svc"); env("MINIO_ROOT_PASSWORD=pw")`, 1},
		{"no container", `redact("DB_PASSWORD=pw")`, 0},
	} {
		if got := fixedPasswords("f_test.go", c.src); len(got) != c.want {
			t.Errorf("%s: fixedPasswords = %q; want %d finding(s)", c.name, got, c.want)
		}
	}
}
