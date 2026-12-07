package generator

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// composeServiceUse is which of docker-compose.yml's optional services a
// project uses. Each is derived from the tree, never chosen: the compose file
// is rendered from it in both lanes (forScaffold, forUpgrade), so a project
// is handed the containers it can bind and no others, and `forge project
// upgrade --check docker-compose.yml` names what a later declaration adds.
//
// postgres, app and app-debug are not here: every service project has them.
// The dev IdP keeps its own gate (HasFrontend, NoIdentity).
type composeServiceUse struct {
	// Observability is forge.yaml's `observability` feature: ClickStack, the
	// OTLP forwarder, the profiles collector and its schema job, and
	// Alertmanager — what deploy/kcl/dev/main.k's `_observability` binds.
	Observability bool
	// ObjectStorage: deploy/kcl declares a forge.Bucket, or binds the
	// compose `minio` service by name.
	ObjectStorage bool
	// KeyValueStore: deploy/kcl declares a forge.KeyValueStore, or binds the
	// compose `valkey` service by name.
	KeyValueStore bool
	// MailCatcher: the project declares users (the compose IdP's mail goes
	// to Mailpit), or deploy/kcl binds the compose `mailpit` service by name.
	MailCatcher bool
}

// The declarations each optional service answers, matched on deploy/kcl's
// code with comments stripped: the scaffolded env files name forge.Bucket
// and the compose services in comments that explain how to turn them on, and
// a comment declares nothing.
var (
	kclDeclaresBucket        = regexp.MustCompile(`\bforge\.Bucket\s*\{|\bservice\s*=\s*"minio"`)
	kclDeclaresKeyValueStore = regexp.MustCompile(`\bforge\.KeyValueStore\s*\{|\bservice\s*=\s*"valkey"`)
	kclBindsMailpit          = regexp.MustCompile(`\bservice\s*=\s*"mailpit"`)
)

// deriveComposeServiceUse reads the project's KCL for what it declares.
// observability is the resolved feature; identity is whether the project
// declares users (the same answer that gates the compose IdP).
//
// With no deploy/kcl to read (projectDir empty, or a tree that has none)
// there is no evidence either way, and every service is kept: dropping one
// a project binds breaks `forge env up`, keeping one it does not is only
// lines in a file it owns.
func deriveComposeServiceUse(projectDir string, observability, identity bool) composeServiceUse {
	use := composeServiceUse{Observability: observability, MailCatcher: identity}
	code, ok := deployKCLCode(projectDir)
	if !ok {
		use.ObjectStorage, use.KeyValueStore, use.MailCatcher = true, true, true
		return use
	}
	use.ObjectStorage = kclDeclaresBucket.MatchString(code)
	use.KeyValueStore = kclDeclaresKeyValueStore.MatchString(code)
	use.MailCatcher = use.MailCatcher || kclBindsMailpit.MatchString(code)
	return use
}

// deployKCLCode is every .k file under projectDir/deploy/kcl, concatenated
// with its comments removed. ok is false when there is no such directory.
func deployKCLCode(projectDir string) (string, bool) {
	if projectDir == "" {
		return "", false
	}
	root := filepath.Join(projectDir, "deploy", "kcl")
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return "", false
	}
	var b strings.Builder
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".k") {
			return nil
		}
		body, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		for _, line := range strings.Split(string(body), "\n") {
			b.WriteString(stripKCLComment(line))
			b.WriteByte('\n')
		}
		return nil
	})
	return b.String(), true
}

// stripKCLComment drops a line's `#` comment, leaving a `#` inside a quoted
// string alone. Docstrings ("""...""") are not tracked across lines; the
// patterns above do not occur in the scaffold's.
func stripKCLComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#':
			return line[:i]
		}
	}
	return line
}
