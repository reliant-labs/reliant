package cluster

// THE SECRET FENCE. A deploy of an env with Bundle.secret_checks = "declared"
// never gets, lists or patches a Secret: a patch counts because its reply holds
// the values. The deploy marks its context with WithSecretReadsFenced, and
// three things follow from the mark:
//
//   - a kubectl command that would read or patch a Secret is refused by
//     KubectlCommand before a process starts, and a client-go request by the
//     transport GuardSecretReads wraps;
//   - an apply takes the stream's Secrets out before any pass that reads or
//     patches (field ownership, the server-side apply itself) and writes them
//     with requests that read nothing (writeSecretsWithoutReading);
//   - a step that cannot be done without reading one says so and names what to
//     declare instead.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

// ErrSecretReadFenced is wrapped by every refusal of a fenced Secret read.
var ErrSecretReadFenced = errors.New("refused to read a Secret")

type secretFenceKey struct{}

// WithSecretReadsFenced returns ctx marked so that nothing built from it reads
// or patches a Secret. reason names the promise being kept and is carried into
// each refusal.
func WithSecretReadsFenced(ctx context.Context, reason string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, secretFenceKey{}, reason)
}

// SecretReadsFenced reports whether ctx forbids reading Secrets, and why.
func SecretReadsFenced(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	reason, ok := ctx.Value(secretFenceKey{}).(string)
	return reason, ok
}

// secretReadVerbs are the kubectl verbs that return an existing object.
// `delete` is among them because kubectl lists the object to see it go, unless
// told --wait=false.
var secretReadVerbs = map[string]bool{
	"get": true, "describe": true, "patch": true, "edit": true, "diff": true,
	"label": true, "annotate": true, "apply": true, "wait": true, "delete": true,
}

// kubectlValueFlags are the non-global flags forge passes that take their value
// as the next argument, so the value is not mistaken for a resource.
var kubectlValueFlags = map[string]bool{
	"-o": true, "--output": true, "-l": true, "--selector": true, "-p": true, "--patch": true,
	"--type": true, "--field-manager": true, "-f": true, "--filename": true, "--timeout": true,
	"--field-selector": true, "--for": true,
}

// kubectlReadsSecret reports the verb of an argument list that would return an
// existing Secret. It judges arguments only: a `-f -` stream is judged by
// refuseSecretStream, where the stream is known.
func kubectlReadsSecret(args []string) (string, bool) {
	verb, rest, ok := kubectlVerb(args)
	if !ok || !secretReadVerbs[verb] || (verb == "delete" && slices.Contains(rest, "--wait=false")) {
		return "", false
	}
	first := true
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if raw, ok := strings.CutPrefix(a, "--raw="); ok {
			return verb, secretAPIPath(raw)
		}
		if strings.HasPrefix(a, "-") {
			switch {
			case a == "--raw" && i+1 < len(rest):
				return verb, secretAPIPath(rest[i+1])
			case kubectlValueFlags[a] || kubectlGlobalFlags[a]:
				i++
			}
			continue
		}
		// The first positional names the resource types; a later one only
		// does in TYPE/NAME form.
		if first {
			for _, r := range strings.Split(a, ",") {
				if isSecretResource(r) {
					return verb, true
				}
			}
			first = false
		} else if strings.Contains(a, "/") && isSecretResource(a) {
			return verb, true
		}
	}
	return "", false
}

func isSecretResource(s string) bool {
	s, _, _ = strings.Cut(s, "/")
	s = strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(s), "."), ".v1")
	return s == "secret" || s == "secrets"
}

// secretAPIPath reports whether an API path addresses core Secrets.
func secretAPIPath(path string) bool {
	if u, err := url.Parse(path); err == nil {
		path = u.Path
	}
	_, after, core := strings.Cut(path, "/api/v1/")
	if !core {
		return false
	}
	parts := strings.Split(strings.Trim(after, "/"), "/")
	if len(parts) >= 3 && parts[0] == "namespaces" {
		parts = parts[2:]
	}
	return len(parts) > 0 && parts[0] == "secrets"
}

// refuseSecretStream refuses a fenced `-f -` command whose stream holds a
// Secret and whose verb would read it.
func refuseSecretStream(ctx context.Context, args []string, stream []byte) error {
	reason, fenced := SecretReadsFenced(ctx)
	if !fenced {
		return nil
	}
	verb, _, ok := kubectlVerb(args)
	if !ok || !secretReadVerbs[verb] {
		return nil
	}
	for _, doc := range splitDocs(string(stream)) {
		if m, parsed := parseDoc(doc); parsed && isCoreSecret(m) {
			return fmt.Errorf("%w (%s): kubectl %s of Secret/%s was not run", ErrSecretReadFenced, reason, verb, m.Metadata.Name)
		}
	}
	return nil
}

// GuardSecretReads wraps a client-go transport (rest.Config.Wrap) so a request
// that would return an existing Secret, made under a fenced context, is refused
// before it is sent.
func GuardSecretReads(next http.RoundTripper) http.RoundTripper {
	return secretGuard{next: next}
}

type secretGuard struct{ next http.RoundTripper }

func (g secretGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	if reason, fenced := SecretReadsFenced(req.Context()); fenced &&
		(req.Method == http.MethodGet || req.Method == http.MethodPatch) && secretAPIPath(req.URL.Path) {
		if req.Body != nil {
			_, _ = io.Copy(io.Discard, req.Body)
			_ = req.Body.Close()
		}
		return nil, fmt.Errorf("%w (%s): %s %s was not sent", ErrSecretReadFenced, reason, req.Method, req.URL.Path)
	}
	return g.next.RoundTrip(req)
}

func isCoreSecret(m parsedDoc) bool {
	return m.Kind == "Secret" && apiGroup(m.APIVersion) == ""
}

// partitionSecretDocs splits a stream into its Namespaces, its Secrets and the
// rest, each in stream order.
func partitionSecretDocs(manifests string) (namespaces, secrets, rest []string) {
	for _, doc := range splitDocs(manifests) {
		m, ok := parseDoc(doc)
		switch {
		case ok && isCoreSecret(m):
			secrets = append(secrets, doc)
		case ok && m.Kind == "Namespace" && apiGroup(m.APIVersion) == "":
			namespaces = append(namespaces, doc)
		default:
			rest = append(rest, doc)
		}
	}
	return namespaces, secrets, rest
}

// ApplySecretWithoutReading writes one Secret document with requests that
// return nothing forge did not send:
//
//   - `create`;
//   - when it exists and the document carries no value, nothing: an empty
//     Secret is a seed something else fills, and writing it would empty it;
//   - when it exists and the document carries values, a PUT of the document
//     (`replace --raw`). The declaration is the whole Secret: a key or
//     annotation another writer added is not kept.
//
// The identity needs `create` and, for the last case, `update` on secrets.
func ApplySecretWithoutReading(ctx context.Context, kctx, namespace, doc string) error {
	return applySecretWithoutReading(ctx, contextKubectl(kctx), namespace, doc)
}

func applySecretWithoutReading(ctx context.Context, run kubectlRun, namespace, doc string) error {
	out, _ := applyOutput(ctx)
	var obj map[string]any
	if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
		return fmt.Errorf("parse a Secret manifest: %w", err)
	}
	md, _ := mapAt(obj, "metadata")
	name := stringAt(md, "name")
	if ns := stringAt(md, "namespace"); ns != "" {
		namespace = ns
	} else if namespace != "" {
		md["namespace"] = namespace
	}
	where := namespace + "/" + name
	body, err := yaml.Marshal(obj)
	if err != nil {
		return fmt.Errorf("encode Secret %s: %w", where, err)
	}
	args := []string{"create", "-f", "-"}
	if namespace != "" {
		args = append(args, "-n", namespace)
	}
	_, stderr, err := run(ctx, args, body)
	switch {
	case err == nil:
		fmt.Fprintf(out, "secret/%s created\n", name)
		return nil
	case !strings.Contains(string(stderr), "(AlreadyExists)"):
		return fmt.Errorf("create Secret %s: %w: %s", where, err, strings.TrimSpace(string(stderr)))
	}
	data, _ := mapAt(obj, "data")
	stringData, _ := mapAt(obj, "stringData")
	annotations, _ := mapAt(md, "annotations")
	if len(data)+len(stringData) != 0 && stringAt(annotations, fieldOwnershipAnnotation) == fieldOwnershipShared {
		return fmt.Errorf("%w: Secret %s is annotated %s: %s, so other writers own some of its keys, and updating it without reading it would drop them; remove the annotation or deliver it with a forge.ExternalSecret",
			ErrSecretReadFenced, where, fieldOwnershipAnnotation, fieldOwnershipShared)
	}
	if len(data)+len(stringData) == 0 {
		fmt.Fprintf(out, "secret/%s unchanged (it exists, and the declaration carries no value)\n", name)
		return nil
	}
	if namespace == "" {
		return fmt.Errorf("replace Secret %s: the manifest names no namespace and the apply has none", name)
	}
	body, err = yaml.YAMLToJSON(body)
	if err != nil {
		return fmt.Errorf("encode Secret %s: %w", where, err)
	}
	path := "/api/v1/namespaces/" + url.PathEscape(namespace) + "/secrets/" + url.PathEscape(name)
	if _, stderr, err := run(ctx, []string{"replace", "--raw", path, "-f", "-"}, body); err != nil {
		return fmt.Errorf("replace Secret %s (needs `update` on secrets; secret_checks = \"declared\" never patches one): %w: %s",
			where, err, strings.TrimSpace(string(stderr)))
	}
	fmt.Fprintf(out, "secret/%s replaced\n", name)
	return nil
}

// writeSecretsWithoutReading is the fenced apply's half for Secrets: it applies
// the stream's Namespaces (so a Secret has somewhere to land), writes each
// Secret, and returns what is left for the ordinary apply. A stream with no
// Secret comes back unchanged.
func writeSecretsWithoutReading(ctx context.Context, kctx, namespace, manifests string) (string, error) {
	namespaces, secrets, rest := partitionSecretDocs(manifests)
	if len(secrets) == 0 {
		return manifests, nil
	}
	if len(namespaces) > 0 {
		if err := applyStreamInNamespace(ctx, kctx, namespace, strings.Join(namespaces, docDelimiter)); err != nil {
			return "", err
		}
	}
	run := contextKubectl(kctx)
	for _, doc := range secrets {
		if err := applySecretWithoutReading(ctx, run, namespace, doc); err != nil {
			return "", err
		}
	}
	return strings.Join(rest, docDelimiter), nil
}
