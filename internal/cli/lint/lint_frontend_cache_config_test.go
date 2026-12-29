package lint

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
)

func TestFrontendLintCacheExternalNpmConfig(t *testing.T) {
	for _, kind := range []string{"userconfig", "globalconfig", "ancestor"} {
		t.Run(kind, func(t *testing.T) {
			stubCacheSys(t)
			r := stubLintRunner(t)
			root := t.TempDir()
			dir := filepath.Join(root, "web")
			writeCacheFile(t, filepath.Join(dir, "package.json"), `{"scripts":{"lint":"eslint ."}}`)
			writeCacheFile(t, filepath.Join(dir, "eslint.config.mjs"), "export default [];\n")
			writeCacheFile(t, filepath.Join(dir, "node_modules/.package-lock.json"), "{}")
			config := map[string]string{
				"userconfig":   filepath.Join(root, "user.npmrc"),
				"globalconfig": filepath.Join(root, "global.npmrc"),
			}
			stubCacheEnv(t, "NPM_CONFIG_USERCONFIG="+config["userconfig"])
			lintCacheNpmConfig = func(gotDir string, env []string) ([]byte, error) {
				if gotDir != dir || len(env) != 1 || env[0] != "NPM_CONFIG_USERCONFIG="+config["userconfig"] {
					t.Fatalf("npm config resolved under different context: %s %v", gotDir, env)
				}
				return json.Marshal(config)
			}
			p := config[kind]
			if kind == "ancestor" {
				p = filepath.Join(root, ".npmrc")
			}
			writeCacheFile(t, p, "ignore-scripts=false\n")
			c := newFrontendLintCache(root, false, func(string) string { return "" })
			lintDir(c, dir, false)
			if fs, _ := lintDir(c, dir, false); cachedNote(fs) == nil || r.calls != 1 {
				t.Fatalf("unchanged config did not cache: calls=%d findings=%+v", r.calls, fs)
			}
			writeCacheFile(t, p, "ignore-scripts=true\n")
			if fs, _ := lintDir(c, dir, false); cachedNote(fs) != nil || r.calls != 2 {
				t.Fatalf("external npm config edit replayed a pass: calls=%d findings=%+v", r.calls, fs)
			}
		})
	}
}

func TestFrontendLintWorkspaceConfigMemberLocalDependency(t *testing.T) {
	stubCacheSys(t)
	r := stubLintRunner(t)
	root := t.TempDir()
	dir := filepath.Join(root, "packages/web")
	shared := filepath.Join(root, "packages/config")
	writeCacheFile(t, filepath.Join(root, "package.json"), `{"workspaces":["packages/*"]}`)
	writeCacheFile(t, filepath.Join(root, "node_modules/.package-lock.json"), "{}")
	writeCacheFile(t, filepath.Join(dir, "package.json"), `{"scripts":{"lint":"eslint ."}}`)
	writeCacheFile(t, filepath.Join(dir, "node_modules/.package-lock.json"), "{}")
	writeCacheFile(t, filepath.Join(dir, "eslint.config.mjs"), "import config from '../config/eslint.config.mjs'; export default config;\n")
	writeCacheFile(t, filepath.Join(shared, "package.json"), `{"devDependencies":{"local-rules":"1"}}`)
	writeCacheFile(t, filepath.Join(shared, "eslint.config.mjs"), "import rules from 'local-rules'; export default rules;\n")
	dep := filepath.Join(shared, "node_modules/local-rules/index.js")
	writeCacheFile(t, filepath.Join(shared, "node_modules/local-rules/package.json"), `{"name":"local-rules"}`)
	writeCacheFile(t, dep, "export default [];\n")
	// Exercise the dependency closure directly too: executable configs are
	// conservatively uncached, but their member-local dependency must be keyed.
	key := func() string {
		h := sha256.New()
		deps, _ := lintDependencies(dir)
		for _, d := range deps {
			if _, err := hashPackageTree(h, d.name, d.dir); err != nil {
				t.Fatal(err)
			}
		}
		return fmt.Sprintf("%x", h.Sum(nil))
	}
	before := key()
	c := newFrontendLintCache(root, false, func(string) string { return "" })
	lintDir(c, dir, false)
	writeCacheFile(t, dep, "export default [{ rules: { semi: 'error' } }];\n")
	if key() == before {
		t.Fatal("member-local dependency edit did not change dependency fingerprint")
	}
	if fs, _ := lintDir(c, dir, false); r.calls != 2 || cachedNote(fs) != nil {
		t.Fatalf("member-local config dependency edit replayed a pass: calls=%d findings=%+v", r.calls, fs)
	}
}
