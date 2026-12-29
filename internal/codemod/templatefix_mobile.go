package codemod

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	projconfig "github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/internal/releasekey"
	"github.com/reliant-labs/forge/internal/templates"
	nativecomponents "github.com/reliant-labs/forge/pkg/components/native"
)

// templatefix_mobile.go — the template fixes the mobile foundation makes to
// files a project owns, and the plumbing the dev-log fix (templatefix_devlog.go)
// shares.
//
// THE RULE every fix here follows. A file is rewritten only when its bytes are
// IDENTICAL to one an earlier forge wrote — the sha256 tables below, each entry
// pinned by a frozen copy of that release's file under testdata/mobile, so the
// tests do not depend on git history — and the rewrite is exactly today's
// template. A file that was edited is never merged, patched or guessed at: when
// it still has the old defect the run lists it under Next with the edit to make.
// A disowned file is left alone (runTemplateFix).
//
// WHAT IS NOT HERE, on purpose. The Expo SDK 52 → 58 upgrade belongs to Expo's
// own tools (`npx expo install --fix`, expo-doctor): expoSDKAdvise only names
// the file. The native sign-in screens, the dev-log forwarder, the
// query-lifecycle adapters, expo-dev.cjs, the config plugin, the Jest harness,
// app/_layout and app.json are FEATURES, not fixes to an old template: adopting
// them is the project's decision, so they stay in the migrations/v1.40.0
// playbook (`forge project rescaffold <path>` writes a missing one). The
// tsconfig `.expo/types` includes churn is cosmetic.

// mobileFoundationVersion is the release the mobile foundation ships in: the
// NEXT_VERSION of the branch that carries these fixes. A fix keyed to a release
// already cut never runs for a project past it (cli.upgradeCodemods).
const mobileFoundationVersion = "v1.49.0"

// playbook names the migration skill section a Next note points at.
const (
	playbookPortable = "forge skill load migrations/v1.40.0 (section 1, \"Portable runtime imports\")"
	playbookDevLog   = "forge skill load migrations/v1.40.0/native-dev-loop (\"Dev-log receivers sanitize output\")"
	playbookMetro    = "forge skill load migrations/v1.40.0/native-dev-loop (\"Generated clients bundle in Metro\")"
	playbookSDK      = "forge skill load migrations/v1.40.0/native-sdk"
)

func init() {
	registerTemplateFix(templateFix{
		name:       "native-public-auth-gate",
		version:    "v1.50.0",
		short:      "Review a native sign-in gate when the app is public",
		long:       "Older native scaffolds gated public apps too. If the project chose --auth-mode none or the ClientApp omits sign_in, remove the gate and use the public no-op auth context. Owned files are never overwritten; follow forge skill load migrations/v1.50.0/native-sign-in (Checks).",
		candidates: frontendFileCandidates([]string{"react-native"}, "app/_layout.tsx"),
		ready:      templateContains(templates.FrontendTemplates(), "react-native/app/_layout.tsx.tmpl", ".Public"),
		rewrite: func(_ string, src []byte) ([]byte, string, string) {
			if !bytes.Contains(src, []byte("<AuthGate")) {
				return nil, "", ""
			}
			return nil, "", "If this app is public (--auth-mode none or ClientApp without sign_in), remove AuthGate and the sign-in route and adopt the no-op auth context; forge skill load migrations/v1.50.0/native-sign-in (Checks). Keep the gate for apps that sign in."
		},
	})
	registerTemplateFix(templateFix{
		name:    "native-portable-runtime-imports",
		version: mobileFoundationVersion,
		short:   "Import the portable /interceptors runtime entry in an Expo app's shared hooks and query client, never the root barrel",
		long: `Move an Expo app's owned shared helpers, and the shared hooks workspace package's,
off the web runtime's root barrel.

The root barrel (@reliantlabs/forge-web-runtime) also re-exports browser-only
modules (the web dev-log forwarder, DOM telemetry), and Metro does not
tree-shake them out of a native production bundle. The portable entry
(@reliantlabs/forge-web-runtime/interceptors) is exported by every published
release of the runtime and is what an Expo app's connect.ts already imports.

In each Expo frontend this replaces src/lib/query-client.ts and
src/hooks/{use-api-query,use-api-mutation,use-join,use-query-resource,
use-optimistic-mutation}.ts, and in a workspace project packages/hooks'
use-api-query.ts and use-api-mutation.ts, with forge's current copy, when the
file is byte for byte one an earlier forge wrote. The ConnectClientError type
import moves to the portable entry; userMessage becomes normalizeError through a
local userFacingMessage with the same copy. query-client.ts also gains the
mutation networkMode "always" default of the native dev loop: a write fired
offline fails now instead of being queued and silently replayed later (opt a
mutation that is safe to queue back in with useMutation({ networkMode:
"online" })).

Web frontends gain nothing and are left alone. An edited file that still imports
the root barrel is listed with the edit to make.`,
		candidates: portableImportCandidates,
		ready:      templateContains(templates.FrontendTemplates(), "shared/src/lib/query-client.ts", "forge-web-runtime/interceptors"),
		rewrite:    rewritePortableImports,
	})

	registerTemplateFix(templateFix{
		name:    "workspace-hooks-lazy-transport",
		version: mobileFoundationVersion,
		short:   "Resolve the shared hooks package's transport at call time, not at import (a service module's client no longer throws before registration)",
		long: `Fix packages/hooks/src/transport.ts of a workspaces project.

Its connectClient() called getApiTransport() while constructing a client, and
generated service modules construct their clients at import, before the
frontend registers its transport with setApiTransport(): importing a service
threw "ApiTransport not initialized". The fixed file hands every client one
forwarding transport whose methods resolve the registered transport on each
call. Calls made before registration still fail explicitly; an operation already
started keeps the transport it began with.

This replaces transport.ts with forge's current copy when it is byte for byte one
an earlier forge wrote, and does the same for the package's tsconfig.json, whose
lib gains "WebWorker" so the AbortSignal the generated hooks take type-checks
without the DOM lib the package deliberately omits. An edited file is listed with
the edit to make; nothing in it is merged.`,
		candidates: globCandidates("packages/hooks/src/transport.ts", "packages/hooks/tsconfig.json"),
		ready:      workspaceHooksReady,
		rewrite:    rewriteWorkspaceHooks,
	})

	registerTemplateFix(templateFix{
		name:    "native-input-ref",
		version: mobileFoundationVersion,
		short:   "Type the native Input's ref from TextInput, so one owned component compiles on React Native's legacy and strict APIs",
		long: `Replace packages/ui-native/src/components/input.tsx with forge's current Input
when it is byte for byte the one an earlier forge copied there.

The old Input typed its forwarded ref as the TextInput class, which React 19 and
React Native 0.87's strict API reject. The current one derives the ref type from
TextInput itself (React.ComponentRef<typeof TextInput>) and annotates the
exported component, so the same owned file typechecks on both. An edited Input is
left alone with a note.`,
		candidates: globCandidates("packages/ui-native/src/components/input.tsx"),
		ready: func() bool {
			return nativeInputCurrent() != nil && strings.Contains(string(nativeInputCurrent()), "InputRef")
		},
		rewrite: rewriteNativeInput,
	})

	registerTemplateFix(templateFix{
		name:    "native-metro-config",
		version: mobileFoundationVersion,
		short:   "Give an Expo app on SDK 58 forge's current metro.config.js (the .js to .ts resolver, the dev-log receiver, the Metro port)",
		long: `Replace an Expo frontend's metro.config.js with forge's current one, when BOTH
hold: the file is byte for byte the one forge wrote through v1.34.0, and the
app is already on Expo SDK 58 or later (package.json's expo dependency). The
current file is written for SDK 58's Metro; it is not valid on SDK 52, so on an
older SDK nothing is rewritten.

What the current file adds: a resolver retry that maps a generated client's
./x_pb.js import to x_pb.ts (buf's import_extension=.js; without it any screen
that imports a generated client fails 'expo export' with 'Unable to resolve'),
the native half of the dev-log receiver (/__forge/log, sanitized the way the web
receivers are), and the linked-runtime watch folders.

An edited metro.config.js, or an unedited one on an older SDK, is listed with the
section of the playbook to follow. The SDK upgrade itself is Expo's: ` + playbookSDK + `.`,
		candidates: frontendFileCandidates([]string{"react-native"}, "metro.config.js"),
		ready:      templateContains(templates.FrontendTemplates(), "react-native/metro.config.js", "resolveRequest"),
		rewriteIn:  rewriteMetroConfig,
	})

	registerTemplateFix(expoSDKAdvise())
	registerTemplateFix(expoPeerPinsAdvise())
}

// sha256Hex is the digest the old-render tables key on.
func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// oldRenders maps the sha256 of a file an earlier forge wrote to the releases
// that wrote it.
type oldRenders map[string]string

func (o oldRenders) match(src []byte) (since string, ok bool) {
	since, ok = o[sha256Hex(src)]
	return
}

// fixFrontendDirs are the project-relative directories of the project's
// frontends of the given kinds ("nextjs", "vite-spa", "react-native"), from the
// frontend inventory (a frontends/<name> directory carrying its framework's
// marker file, or a site's root app), in lexical order. A frontend declared in
// KCL at a custom path is not found without a render: the playbook covers it.
func fixFrontendDirs(dir string, kinds ...string) []string {
	cfg := &projconfig.ProjectConfig{}
	projconfig.ResolveInventoryAtLoad(cfg, dir)
	var out []string
	for _, fe := range cfg.Frontends {
		if !slices.Contains(kinds, projconfig.NormalizeFrontendKind(fe.Type)) {
			continue
		}
		if rel, ok := fe.Dir("."); ok && rel != "" {
			out = append(out, path.Clean(rel))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// frontendFileCandidates lists each rel (a path below a frontend's root) in every
// frontend of one of the kinds.
func frontendFileCandidates(kinds []string, rels ...string) func(dir string) ([]string, error) {
	return func(dir string) ([]string, error) {
		var out []string
		for _, fe := range fixFrontendDirs(dir, kinds...) {
			for _, rel := range rels {
				out = append(out, path.Join(fe, rel))
			}
		}
		return out, nil
	}
}

// ---- shared helpers and query client (Expo frontends, packages/hooks) -------

// sharedHelper is one owned file the shared template root writes into every
// frontend.
type sharedHelper struct {
	rel  string // below the frontend root
	tmpl string // below the frontend template category
	old  oldRenders
}

var sharedHelpers = []sharedHelper{
	{"src/lib/query-client.ts", "shared/src/lib/query-client.ts", oldRenders{
		"35f7406e9637d718b99bc5d1626cef41d08ad611cb74154227edb444236476c5": "v1.0.15 to v1.34.0",
	}},
	{"src/hooks/use-api-query.ts", "shared/src/hooks/use-api-query.ts", oldRenders{
		"5faf5277fce7612c58ca3ef259a8c6e4d604856741b2c6615a4fab497ecde09f": "v1.0.1 to v1.34.0",
	}},
	{"src/hooks/use-api-mutation.ts", "shared/src/hooks/use-api-mutation.ts", oldRenders{
		"afa12fce325943640ade8453076e9b732f435283181d3a949b8f04791107924d": "v1.0.0 to v1.34.0",
	}},
	{"src/hooks/use-join.ts", "shared/src/hooks/use-join.ts", oldRenders{
		"06b33d2944f79f734fa76006e66489fb7e1910e92719e867522e83211cd0ce09": "v1.0.1 to v1.34.0",
	}},
	{"src/hooks/use-query-resource.ts", "shared/src/hooks/use-query-resource.ts", oldRenders{
		"425dc9549a96c403e127b411a87e958f2bf0e8072317965063ef5810f5de5484": "v1.0.0 to v1.34.0",
	}},
	{"src/hooks/use-optimistic-mutation.ts", "shared/src/hooks/use-optimistic-mutation.ts", oldRenders{
		"38cde28457eb2a253ca35c04e239bdafdcece691b124b86265acbfd0b94e1fa7": "v1.0.1 to v1.34.0",
	}},
}

// workspaceHook is one owned file of the shared hooks package (packages/hooks)
// forge writes from a Go literal (generator.WorkspaceHooksStarter).
type workspaceHook struct {
	rel string // below packages/hooks
	old oldRenders
}

var workspaceHooks = []workspaceHook{
	{"src/transport.ts", oldRenders{
		"c357064f6f40fbe2c9bff8efae9f273f094866e374c70e86a8f13b82dce108b2": "v1.0.0 to v1.34.0",
	}},
	{"src/use-api-query.ts", oldRenders{
		"e7a40cac6a0bc7b1039e74373d93a270e820c34b593e4f3f538cf2fac48de999": "v1.0.0 to v1.34.0",
	}},
	{"src/use-api-mutation.ts", oldRenders{
		"04179a77166ad3c346996f3b4bbe7309caacd50dab01b3140a5e63359fd61f40": "v1.0.0 to v1.34.0",
	}},
	{"tsconfig.json", oldRenders{
		"2232f2d947b62bae5f642ddf351fcc6722a168a371f5cc2c43c15cfaafaf50d6": "v1.0.0 to v1.34.0",
	}},
}

func workspaceHooksReady() bool {
	starter := generator.WorkspaceHooksStarter()
	return strings.Contains(starter["src/transport.ts"], "forwardingTransport") &&
		strings.Contains(starter["tsconfig.json"], "WebWorker") &&
		strings.Contains(starter["src/use-api-query.ts"], "forge-web-runtime/interceptors")
}

const workspaceHooksDir = "packages/hooks"

// portableImportCandidates: the Expo frontends' shared helpers, and the two
// workspace hooks that import the runtime's ConnectClientError type.
func portableImportCandidates(dir string) ([]string, error) {
	var rels []string
	for _, h := range sharedHelpers {
		rels = append(rels, h.rel)
	}
	out, _ := frontendFileCandidates([]string{"react-native"}, rels...)(dir)
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(workspaceHooksDir), "package.json")); err == nil {
		out = append(out, path.Join(workspaceHooksDir, "src/use-api-query.ts"), path.Join(workspaceHooksDir, "src/use-api-mutation.ts"))
	}
	return out, nil
}

// rootBarrelImport is an import of the runtime's root barrel.
var rootBarrelImport = regexp.MustCompile(`from\s+["']@reliantlabs/forge-web-runtime["']`)

func rewritePortableImports(rel string, src []byte) (out []byte, note, next string) {
	var (
		old     oldRenders
		current []byte
	)
	if hook, ok := strings.CutPrefix(rel, workspaceHooksDir+"/"); ok {
		for _, h := range workspaceHooks {
			if h.rel == hook {
				old, current = h.old, []byte(generator.WorkspaceHooksStarter()[hook])
			}
		}
	} else {
		for _, h := range sharedHelpers {
			if strings.HasSuffix(rel, "/"+h.rel) || rel == h.rel {
				cur, err := templates.FrontendTemplates().Get(h.tmpl)
				if err != nil {
					return nil, "", ""
				}
				old, current = h.old, cur
			}
		}
	}
	if current == nil {
		return nil, "", ""
	}
	if bytes.Equal(src, current) {
		return nil, "", ""
	}
	if since, ok := old.match(src); ok {
		return current, "import the portable /interceptors runtime entry (forge's " + since + " copy used the root barrel, which pulls browser-only modules into a Metro bundle)", ""
	}
	if rootBarrelImport.Match(src) {
		return nil, "", "imports the runtime's root barrel (@reliantlabs/forge-web-runtime), which drags browser-only modules into Metro bundles: import from \"@reliantlabs/forge-web-runtime/interceptors\" instead, and use normalizeError where userMessage was (" + playbookPortable + ")"
	}
	return nil, "", ""
}

// ---- workspace hooks: lazy transport, WebWorker lib --------------------------

func rewriteWorkspaceHooks(rel string, src []byte) (out []byte, note, next string) {
	hook := strings.TrimPrefix(rel, workspaceHooksDir+"/")
	for _, h := range workspaceHooks {
		if h.rel != hook || (hook != "src/transport.ts" && hook != "tsconfig.json") {
			continue
		}
		current := []byte(generator.WorkspaceHooksStarter()[hook])
		if bytes.Equal(src, current) {
			return nil, "", ""
		}
		if _, ok := h.old.match(src); ok {
			if hook == "tsconfig.json" {
				return current, "add the WebWorker lib so the AbortSignal the generated hooks take type-checks (the package stays DOM-free)", ""
			}
			return current, "resolve the registered transport on each call, so a generated service module no longer throws before setApiTransport() ran", ""
		}
		if hook == "src/transport.ts" && strings.Contains(string(src), "createClient(service, getApiTransport())") {
			return nil, "", "connectClient calls getApiTransport() while constructing a client, so importing a generated service throws before the frontend registers its transport: give createClient a forwarding transport whose unary/stream resolve getApiTransport() on each call (" + playbookForwarding + ")"
		}
		if hook == "tsconfig.json" && !strings.Contains(string(src), "WebWorker") && strings.Contains(string(src), `"lib"`) && !strings.Contains(string(src), `"DOM"`) {
			return nil, "", `add "WebWorker" to compilerOptions.lib so the AbortSignal the generated hooks take type-checks (` + playbookForwarding + `)`
		}
	}
	return nil, "", ""
}

const playbookForwarding = "forge skill load migrations/v1.40.0 (section 1, \"Shared workspace transport\")"

// ---- native Input ------------------------------------------------------------

var nativeInputOld = oldRenders{
	"23e660a56d5acfff2e5be04ef18c7c4ea28679377ac8bfc2c21ae145c0fc55dd": "v1.0.0 to v1.34.0",
}

func nativeInputCurrent() []byte {
	s, err := nativecomponents.NewLibrary().Get("input")
	if err != nil {
		return nil
	}
	return []byte(s)
}

func rewriteNativeInput(_ string, src []byte) (out []byte, note, next string) {
	current := nativeInputCurrent()
	if current == nil || bytes.Equal(src, current) {
		return nil, "", ""
	}
	if _, ok := nativeInputOld.match(src); ok {
		return current, "type the forwarded ref from TextInput (React.ComponentRef) so the owned component compiles on React 19 and React Native's strict API", ""
	}
	if strings.Contains(string(src), "React.forwardRef<TextInput,") {
		return nil, "", "forwards its ref typed as the TextInput class, which React 19 and React Native 0.87's strict API reject: type it as React.ComponentRef<typeof TextInput> (the library's input.tsx has the exact shape: `forge component add input` prints it)"
	}
	return nil, "", ""
}

// ---- metro.config.js ---------------------------------------------------------

// metroOld is metro.config.js as forge wrote it from v1.0.1 through v1.34.0.
var metroOld = oldRenders{
	"e8726d806846fcfe18689056e3529321812c136e21e357aedaa099a309eb58b3": "v1.0.1 to v1.34.0",
}

// expoSDKMajor is the major version the app's package.json pins expo to, 0 when
// it declares none or a range this cannot read ("~52.0.0", "58.1.4", "^58").
func expoSDKMajor(dir, frontendDir string) int {
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(frontendDir), "package.json"))
	if err != nil {
		return 0
	}
	var pkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if json.Unmarshal(b, &pkg) != nil {
		return 0
	}
	m := regexp.MustCompile(`\d+`).FindString(pkg.Dependencies["expo"])
	n, _ := strconv.Atoi(m)
	return n
}

func rewriteMetroConfig(dir, rel string, src []byte) (out []byte, note, next string) {
	current, err := templates.FrontendTemplates().Get("react-native/metro.config.js")
	if err != nil || bytes.Equal(src, current) {
		return nil, "", ""
	}
	if _, ok := metroOld.match(src); ok {
		if expoSDKMajor(dir, path.Dir(rel)) >= 58 {
			return current, "use forge's SDK 58 metro config: the .js to .ts resolver for generated clients, the native dev-log receiver and the linked-runtime watch folders", ""
		}
		return nil, "", "is forge's pre-v1.40.0 metro.config.js and lacks the .js to .ts resolver, so a screen importing a generated client fails 'expo export' with 'Unable to resolve \"..._pb.js\"'. The SDK 58 file is not valid on this app's SDK: add the resolveRequest block by hand now (" + playbookMetro + "), then take the whole file after the SDK upgrade (" + playbookSDK + ")"
	}
	if !strings.Contains(string(src), "resolveRequest") {
		return nil, "", "lacks the .js to .ts resolver for generated clients, so a screen importing one fails 'expo export' with 'Unable to resolve \"..._pb.js\"': add the resolveRequest block (" + playbookMetro + ")"
	}
	return nil, "", ""
}

// ---- Expo SDK (advise only) --------------------------------------------------

func expoSDKAdvise() templateFix {
	return templateFix{
		name:    "native-expo-sdk-58",
		version: mobileFoundationVersion,
		short:   "Name an Expo app still below SDK 58 (forge's scaffold is on 58): upgrade with Expo's tools, one SDK at a time",
		long: `Name each Expo frontend whose package.json pins expo below 58.

This rewrites nothing, by design. Dependency resolution belongs to Expo's own
tools, and package.json is the file a project edits most, so a rewrite would
almost never match and a wrong guess breaks installs. Upgrade one SDK at a time
with 'npx expo install expo@~N.0.0 --fix' and 'npx expo-doctor', after the
foundation repairs of the v1.40.0 playbook: ` + playbookSDK + `.

'forge project disown <path>' keeps an app on its SDK and silences the note.`,
		candidates: frontendFileCandidates([]string{"react-native"}, "package.json"),
		ready:      templateContains(templates.FrontendTemplates(), "react-native/package.json.tmpl", `"expo": "58.`),
		rewrite: func(rel string, src []byte) (out []byte, note, next string) {
			var pkg struct {
				Dependencies map[string]string `json:"dependencies"`
			}
			if json.Unmarshal(src, &pkg) != nil {
				return nil, "", ""
			}
			expo := pkg.Dependencies["expo"]
			m := regexp.MustCompile(`\d+`).FindString(expo)
			n, err := strconv.Atoi(m)
			if err != nil || n >= 58 {
				return nil, "", ""
			}
			return nil, "", fmt.Sprintf("declares expo %q, below the SDK 58 the forge scaffold is on: upgrade one SDK at a time with Expo's tools (%s)", expo, playbookSDK)
		},
	}
}

// ---- native peers Expo leaves open (advise only) -----------------------------

// expoOpenPeers are the native modules expo-router and expo-modules-core take as
// peers at any version, which pnpm therefore installs at their newest release.
var expoOpenPeers = []string{"react-native-gesture-handler", "react-native-reanimated", "react-native-worklets"}

func expoPeerPinsAdvise() templateFix {
	return templateFix{
		name:    "native-expo-peer-pins",
		version: releasekey.Next,
		short:   "Name an Expo app that leaves reanimated, worklets or gesture-handler to float to their newest releases",
		long: `Name each Expo frontend on SDK 58 or later whose package.json does not declare
react-native-gesture-handler, react-native-reanimated and react-native-worklets.

expo-router and expo-modules-core take all three as peers at any version, so
pnpm installs the newest release of each, not the one the Expo SDK was built
with. react-native-worklets 0.15 does so on SDK 58 and the Android build fails
in expo-modules-worklets ("Define WORKLETS_STABLE_API_TARGET"). A lockfile
written before that release keeps building until it is updated or recreated.

This rewrites nothing: 'npx expo install' picks the SDK's own versions. Run it in
the frontend's directory, commit package.json and the lockfile, and rebuild the
native app. 'forge project disown <path>' silences the note.`,
		candidates: frontendFileCandidates([]string{"react-native"}, "package.json"),
		ready:      templateContains(templates.FrontendTemplates(), "react-native/package.json.tmpl", `"react-native-worklets": `),
		rewrite: func(_ string, src []byte) (out []byte, note, next string) {
			var pkg struct {
				Dependencies    map[string]string `json:"dependencies"`
				DevDependencies map[string]string `json:"devDependencies"`
			}
			if json.Unmarshal(src, &pkg) != nil {
				return nil, "", ""
			}
			if major, err := strconv.Atoi(regexp.MustCompile(`\d+`).FindString(pkg.Dependencies["expo"])); err != nil || major < 58 {
				return nil, "", ""
			}
			var missing []string
			for _, name := range expoOpenPeers {
				if pkg.Dependencies[name] == "" && pkg.DevDependencies[name] == "" {
					missing = append(missing, name)
				}
			}
			if len(missing) == 0 {
				return nil, "", ""
			}
			return nil, "", fmt.Sprintf("does not declare %s, so an install without the current lockfile (or a 'pnpm update') takes the newest releases, and react-native-worklets 0.15 fails the Android build: run 'npx expo install %s' in that directory, then rebuild the native app",
				strings.Join(missing, ", "), strings.Join(missing, " "))
		},
	}
}
