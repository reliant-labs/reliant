package secretroll

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestBuild(t *testing.T) {
	objs, err := Build(Spec{Namespace: "app", Secrets: []string{"cp-read", "b", "cp-read"}, Labels: map[string]string{"forge.dev/cluster": "prod"}, ImagePullSecrets: []string{"pull"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := objs.Role.Rules[0].ResourceNames; strings.Join(got, ",") != "b,cp-read" {
		t.Errorf("the roller reads exactly the followed Secrets, sorted and distinct: %v", got)
	}
	for _, r := range objs.Role.Rules {
		for _, v := range r.Verbs {
			if v == "delete" || v == "create" || v == "update" || v == "watch" {
				t.Errorf("the roller needs no %s: %+v", v, r)
			}
		}
	}
	c := objs.CronJob
	if c.Spec.Schedule != DefaultSchedule || string(c.Spec.ConcurrencyPolicy) != "Forbid" || c.Spec.JobTemplate.Spec.Template.Spec.Containers[0].Image != DefaultImage {
		t.Errorf("defaults: schedule %q, policy %q, image %q", c.Spec.Schedule, c.Spec.ConcurrencyPolicy, c.Spec.JobTemplate.Spec.Template.Spec.Containers[0].Image)
	}
	if !strings.Contains(DefaultImage, "@sha256:") {
		t.Errorf("the default image is pinned by digest: %s", DefaultImage)
	}
	pod := c.Spec.JobTemplate.Spec.Template
	if pod.Labels[PodLabel] != Name || pod.Spec.ServiceAccountName != Name || pod.Spec.Containers[0].Env[0].Value != "app" {
		t.Errorf("pod = %+v", pod)
	}
	if c.Labels["forge.dev/cluster"] != "prod" || pod.Labels["forge.dev/cluster"] != "" {
		t.Errorf("routing labels go on the objects, never the pod: %v / %v", c.Labels, pod.Labels)
	}
	if objs.ServiceAccount.ImagePullSecrets[0].Name != "pull" {
		t.Errorf("pull secrets = %v", objs.ServiceAccount.ImagePullSecrets)
	}

	o, _ := Build(Spec{Namespace: "app", Secrets: []string{"s"}, Image: "mirror/k8s:1", Schedule: "0 * * * *"})
	if o.CronJob.Spec.Schedule != "0 * * * *" || o.CronJob.Spec.JobTemplate.Spec.Template.Spec.Containers[0].Image != "mirror/k8s:1" {
		t.Error("image and schedule are tunable")
	}
	for _, bad := range []Spec{{Secrets: []string{"s"}}, {Namespace: "app"}, {Namespace: "app", Secrets: []string{""}}} {
		if _, err := Build(bad); err == nil {
			t.Errorf("%+v: want an error", bad)
		}
	}

	docs, err := objs.Manifests()
	if err != nil || len(docs) != 5 {
		t.Fatalf("manifests: %d, %v", len(docs), err)
	}
	raw, _ := json.Marshal(docs)
	if strings.Contains(string(raw), "creationTimestamp") || strings.Contains(string(raw), `"status"`) {
		t.Errorf("manifests carry typed-object noise: %s", raw)
	}
}

// fakeKubectl is a POSIX stand-in for kubectl over a directory: <kind>.json
// are the workload lists, secrets/<name>.json the Secrets, and every patch is
// applied to the matching item of the list with jq and logged to patches.log.
const fakeKubectl = `#!/bin/sh
d="$FAKE_KUBECTL_DIR"
[ "$1" = "-n" ] && shift 2
verb=$1; shift
case "$verb $1" in
"get deployments"|"get statefulsets"|"get daemonsets")
  cat "$d/$1.json" 2>/dev/null || echo '{"items":[]}'; exit 0 ;;
"get secret")
  if [ -f "$d/secrets/$2.denied" ]; then echo "Error from server (Forbidden): secrets \"$2\" is forbidden" >&2; exit 1; fi
  if [ -f "$d/secrets/$2.json" ]; then cat "$d/secrets/$2.json"; exit 0; fi
  echo "Error from server (NotFound): secrets \"$2\" not found" >&2; exit 1 ;;
"patch deployments"|"patch statefulsets"|"patch daemonsets")
  kind=$1 name=$2; shift 2
  manager="" patch=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --field-manager=*) manager=${1#--field-manager=} ;;
      -p) patch=$2; shift ;;
    esac
    shift
  done
  printf '%s %s %s %s\n' "$kind" "$name" "$manager" "$patch" >> "$d/patches.log"
  jq --arg n "$name" --argjson p "$patch" '.items |= map(if .metadata.name == $n then . * $p else . end)' "$d/$kind.json" > "$d/tmp" && mv "$d/tmp" "$d/$kind.json"
  exit 0 ;;
esac
echo "fake kubectl: unexpected call: $verb $*" >&2
exit 64
`

// fakeKubectlBin is the directory holding fakeKubectl, written once by
// TestMain before any test runs. Written per test, a parallel test's fork
// could inherit the file's open write descriptor; exec then fails with
// ETXTBSY and sh goes on down PATH to a real kubectl.
var fakeKubectlBin string

// unreachableKubeconfig is the KUBECONFIG every script run gets: should a
// real kubectl ever run in the fake's place, it reaches no cluster.
const unreachableKubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: none
  cluster:
    server: https://127.0.0.1:1
contexts:
- name: none
  context:
    cluster: none
current-context: none
`

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "secretroll-kubectl-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(fakeKubectl), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(dir, "kubeconfig"), []byte(unreachableKubeconfig), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fakeKubectlBin = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

type rollerWorld struct {
	t   *testing.T
	dir string
}

func newRollerWorld(t *testing.T) *rollerWorld {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the roller script is POSIX sh and runs in a Linux container; covered on Linux")
	}
	for _, tool := range []string{"jq", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed; the roller's image ships it and CI runners do", tool)
		}
	}
	w := &rollerWorld{t: t, dir: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(w.dir, "secrets"), 0o755); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *rollerWorld) write(name string, v any) {
	w.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.dir, name), b, 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *rollerWorld) secret(name, dataHash string) {
	md := map[string]any{"name": name, "resourceVersion": "7", "uid": "uid-" + name}
	if dataHash != "" {
		md["annotations"] = map[string]any{"reconcile.external-secrets.io/data-hash": dataHash}
	}
	w.write("secrets/"+name+".json", map[string]any{"metadata": md})
}

func workload(name, follow string) map[string]any {
	tpl := map[string]any{}
	if follow != "" {
		tpl["metadata"] = map[string]any{"annotations": map[string]any{"forge.dev/secret-follow": follow}}
	}
	return map[string]any{"metadata": map[string]any{"name": name}, "spec": map[string]any{"template": tpl}}
}

func (w *rollerWorld) run() (string, error) {
	w.t.Helper()
	cmd := exec.Command("sh", "-c", Script)
	cmd.Env = cmd.Environ()
	for i, entry := range cmd.Env {
		if path, ok := strings.CutPrefix(entry, "PATH="); ok {
			cmd.Env[i] = "PATH=" + fakeKubectlBin + ":" + path
		}
	}
	cmd.Env = append(cmd.Env, "ROLL_NAMESPACE=app", "FAKE_KUBECTL_DIR="+w.dir,
		"KUBECONFIG="+filepath.Join(fakeKubectlBin, "kubeconfig"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (w *rollerWorld) list(kind string) map[string]map[string]any {
	w.t.Helper()
	b, err := os.ReadFile(filepath.Join(w.dir, kind+".json"))
	if err != nil {
		w.t.Fatal(err)
	}
	var l struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		w.t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, it := range l.Items {
		out[it["metadata"].(map[string]any)["name"].(string)] = it
	}
	return out
}

func annotation(obj map[string]any, key string, path ...string) string {
	cur := obj
	for _, p := range path {
		cur, _ = cur[p].(map[string]any)
	}
	md, _ := cur["metadata"].(map[string]any)
	ann, _ := md["annotations"].(map[string]any)
	v, _ := ann[key].(string)
	return v
}

func (w *rollerWorld) patches() string {
	b, _ := os.ReadFile(filepath.Join(w.dir, "patches.log"))
	return string(b)
}

func TestScript_RecordsThenRollsOnAChange(t *testing.T) {
	w := newRollerWorld(t)
	w.secret("cp-read", "h1")
	w.write("deployments.json", map[string]any{"items": []any{workload("api", "cp-read"), workload("other", "")}})
	w.write("statefulsets.json", map[string]any{"items": []any{workload("worker", "cp-read")}})

	// First pass: record only. A deploy never rolls twice.
	out, err := w.run()
	if err != nil {
		t.Fatalf("first run: %v\n%s", err, out)
	}
	api := w.list("deployments")["api"]
	seen := annotation(api, AnnotationSeen)
	if seen == "" || annotation(api, AnnotationRolled, "spec", "template") != "" {
		t.Fatalf("the first pass records without rolling: seen %q rolled %q\n%s", seen, annotation(api, AnnotationRolled, "spec", "template"), out)
	}
	if annotation(w.list("deployments")["other"], AnnotationSeen) != "" {
		t.Error("a workload that follows nothing is never touched")
	}
	if !strings.Contains(w.patches(), " "+FieldManager+" ") {
		t.Errorf("patches go under the roller's own field manager: %s", w.patches())
	}

	// Unchanged: nothing to do.
	before := w.patches()
	if out, err := w.run(); err != nil || w.patches() != before {
		t.Fatalf("an unchanged Secret patches nothing: %v\n%s\n%s", err, out, w.patches())
	}

	// The store rotated the value and ESO synced it: both consumers roll.
	w.secret("cp-read", "h2")
	out, err = w.run()
	if err != nil {
		t.Fatalf("rotation run: %v\n%s", err, out)
	}
	api = w.list("deployments")["api"]
	worker := w.list("statefulsets")["worker"]
	rolled := annotation(api, AnnotationRolled, "spec", "template")
	if rolled == "" || rolled == seen || annotation(api, AnnotationSeen) != rolled {
		t.Errorf("api rolls to the new fingerprint: seen %q rolled %q", annotation(api, AnnotationSeen), rolled)
	}
	if annotation(worker, AnnotationRolled, "spec", "template") != rolled {
		t.Errorf("the StatefulSet reading the same Secret rolls too: %v", worker)
	}
	if !strings.Contains(out, "deployments/api: rolled") {
		t.Errorf("the run says what it rolled:\n%s", out)
	}
}

func TestScript_AbsentSecretThenSyncedRolls(t *testing.T) {
	w := newRollerWorld(t)
	w.write("deployments.json", map[string]any{"items": []any{workload("api", "cp-read")}})
	if out, err := w.run(); err != nil {
		t.Fatalf("an absent Secret is a version, not an error: %v\n%s", err, out)
	}
	// ESO writes it for the first time (a minted token was approved): the pod
	// that started without it rolls to read it.
	w.secret("cp-read", "")
	if out, err := w.run(); err != nil || annotation(w.list("deployments")["api"], AnnotationRolled, "spec", "template") == "" {
		t.Fatalf("want a roll once the Secret exists: %v\n%s", err, out)
	}
}

// oldSeen is AnnotationSeen as a forge without AnnotationVersions writes it.
func oldSeen(state string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(state)))[:16]
}

// release applies a release to the Deployment api: its followed Secrets change,
// the roller's annotations stay.
func (w *rollerWorld) release(follow string) {
	w.t.Helper()
	api := w.list("deployments")["api"]
	tpl := api["spec"].(map[string]any)["template"].(map[string]any)
	tpl["metadata"].(map[string]any)["annotations"].(map[string]any)["forge.dev/secret-follow"] = follow
	w.write("deployments.json", map[string]any{"items": []any{api}})
}

// pass runs the roller once and returns what it did to the Deployment api:
// "" (no patch), "recorded" or "rolled".
func (w *rollerWorld) pass() string {
	w.t.Helper()
	patches := w.patches()
	rolled := annotation(w.list("deployments")["api"], AnnotationRolled, "spec", "template")
	if out, err := w.run(); err != nil {
		w.t.Fatalf("run: %v\n%s", err, out)
	}
	switch {
	case annotation(w.list("deployments")["api"], AnnotationRolled, "spec", "template") != rolled:
		return "rolled"
	case w.patches() != patches:
		return "recorded"
	}
	return ""
}

func TestScript_RollsForAChangedVersionNotForAChangedList(t *testing.T) {
	// Every case starts from a, b and gone (which does not exist) at version 1,
	// followed and seen.
	for name, tc := range map[string]struct {
		follow string            // the release's list; "" is no release
		change map[string]string // the Secrets that change before the pass
		want   string
	}{
		"nothing":                               {},
		"one added":                             {follow: "a,b,c,gone", want: "recorded"},
		"one added that does not exist":         {follow: "a,absent,b,gone", want: "recorded"},
		"one removed":                           {follow: "a,gone", want: "recorded"},
		"one swapped for another":               {follow: "a,c,gone", want: "recorded"},
		"one changed":                           {change: map[string]string{"b": "b2"}, want: "rolled"},
		"a missing one appears":                 {change: map[string]string{"gone": "g1"}, want: "rolled"},
		"one added while another changed":       {follow: "a,b,c,gone", change: map[string]string{"a": "a2"}, want: "rolled"},
		"one removed while another changed":     {follow: "a,gone", change: map[string]string{"a": "a2"}, want: "rolled"},
		"one removed that changed":              {follow: "a,gone", change: map[string]string{"b": "b2"}, want: "recorded"},
		"one added whose name ends like a's":    {follow: "a,b,gone,x-a", want: "recorded"},
		"one added while a missing one appears": {follow: "a,b,c,gone", change: map[string]string{"gone": "g1"}, want: "rolled"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newRollerWorld(t)
			for _, s := range []string{"a", "b", "c", "x-a"} {
				w.secret(s, s+"1")
			}
			w.write("deployments.json", map[string]any{"items": []any{workload("api", "a,b,gone")}})
			if got := w.pass(); got != "recorded" {
				t.Fatalf("the first pass %q, want recorded", got)
			}
			if tc.follow != "" {
				w.release(tc.follow)
			}
			for s, v := range tc.change {
				w.secret(s, v)
			}
			if got := w.pass(); got != tc.want {
				t.Errorf("got %q, want %q\n%s", got, tc.want, w.patches())
			}
			if got := w.pass(); got != "" {
				t.Errorf("the pass after it did it again: %q\n%s", got, w.patches())
			}
		})
	}
}

func TestScript_AnAddedSecretIsFollowedFromThenOn(t *testing.T) {
	w := newRollerWorld(t)
	w.secret("a", "a1")
	w.secret("b", "b1")
	w.write("deployments.json", map[string]any{"items": []any{workload("api", "a")}})
	w.pass()
	w.release("a,b")
	w.pass()
	w.secret("b", "b2")
	if got := w.pass(); got != "rolled" {
		t.Errorf("a change of the added Secret: %q, want rolled", got)
	}
}

// A change that leads back to the versions of the last roll still has to roll.
func TestScript_RollsBackToTheVersionsOfTheLastRoll(t *testing.T) {
	w := newRollerWorld(t)
	w.secret("a", "a1")
	w.secret("b", "b0")
	w.write("deployments.json", map[string]any{"items": []any{workload("api", "a,b")}})
	w.pass()
	w.secret("b", "b1")
	if got := w.pass(); got != "rolled" {
		t.Fatalf("the first change: %q, want rolled", got)
	}
	w.release("a")
	w.pass()
	w.secret("b", "b2")
	w.release("a,b")
	if got := w.pass(); got != "recorded" {
		t.Fatalf("b followed again: %q, want recorded", got)
	}
	w.secret("b", "b1")
	if got := w.pass(); got != "rolled" {
		t.Errorf("b back at the version of the last roll: %q, want rolled", got)
	}
}

func TestScript_TheOldFormat(t *testing.T) {
	const state = "a=a1;b=b1;gone=absent;"
	for name, tc := range map[string]struct {
		seen, versions, want string
	}{
		"matches":                                {seen: oldSeen(state), want: "recorded"},
		"differs":                                {seen: oldSeen("a=a0;b=b1;gone=absent;"), want: "rolled"},
		"matches, beside versions of a former":   {seen: oldSeen(state), versions: "0123456789abcdef;a=0123456789abcdef;", want: "recorded"},
		"differs, beside versions of a former":   {seen: oldSeen("a=a0;"), versions: "0123456789abcdef;c=0123456789abcdef;", want: "rolled"},
		"an emptied annotation is as never seen": {seen: "", want: "recorded"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newRollerWorld(t)
			w.secret("a", "a1")
			w.secret("b", "b1")
			api := workload("api", "a,b,gone")
			ann := map[string]any{AnnotationSeen: tc.seen}
			if tc.versions != "" {
				ann[AnnotationVersions] = tc.versions
			}
			api["metadata"].(map[string]any)["annotations"] = ann
			w.write("deployments.json", map[string]any{"items": []any{api}})
			if got := w.pass(); got != tc.want {
				t.Errorf("got %q, want %q\n%s", got, tc.want, w.patches())
			}
			// An older forge's script compares exactly this, so a return to it
			// rolls nothing.
			if got := annotation(w.list("deployments")["api"], AnnotationSeen); got != oldSeen(state) {
				t.Errorf("%s = %q, want what an older forge writes, %q", AnnotationSeen, got, oldSeen(state))
			}
			if got := w.pass(); got != "" {
				t.Errorf("the pass after it did it again: %q\n%s", got, w.patches())
			}
		})
	}
}

func TestScript_AnUnreadableSecretChangesNothing(t *testing.T) {
	w := newRollerWorld(t)
	w.secret("a", "a1")
	w.secret("b", "b1")
	w.write("deployments.json", map[string]any{"items": []any{workload("api", "a,b"), workload("other", "a")}})
	if out, err := w.run(); err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	before := w.list("deployments")["api"]
	w.secret("a", "a2")
	w.write("secrets/b.denied", true)
	out, err := w.run()
	if err == nil || !strings.Contains(out, "deployments/api: could not read") {
		t.Fatalf("want a failed run that names the workload: %v\n%s", err, out)
	}
	if after := w.list("deployments"); !reflect.DeepEqual(after["api"], before) || annotation(after["other"], AnnotationRolled, "spec", "template") == "" {
		t.Errorf("only the workload that reads it waits: %v", after)
	}
	if err := os.Remove(filepath.Join(w.dir, "secrets", "b.denied")); err != nil {
		t.Fatal(err)
	}
	if got := w.pass(); got != "rolled" {
		t.Errorf("once it is readable, the change is still found: %q, want rolled", got)
	}
}

func TestScript_TheVersionsShowNoDataHash(t *testing.T) {
	w := newRollerWorld(t)
	w.secret("a", "data-hash-of-a")
	w.write("deployments.json", map[string]any{"items": []any{workload("api", "a")}})
	w.pass()
	api := w.list("deployments")["api"]
	if got := annotation(api, AnnotationVersions); !regexp.MustCompile(`^[0-9a-f]{16};a=[0-9a-f]{16};$`).MatchString(got) {
		t.Errorf("%s = %q", AnnotationVersions, got)
	}
	if strings.Contains(w.patches(), "data-hash-of-a") || strings.Contains(annotation(api, AnnotationVersions), oldSeen("a=data-hash-of-a")) {
		t.Errorf("neither the data hash nor a hash over name and data hash alone: %s", w.patches())
	}
}
