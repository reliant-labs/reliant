package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// lastAppliedAnnotation is where a client-side `kubectl apply` keeps the
// manifest it sent. On a Secret that is a second copy of every value, printed
// by whatever prints metadata.
const lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// dropSecretLastApplied removes that annotation from every live Secret the
// stream is about to write.
//
// forge applies as kubectl's default server-side manager, and for that manager
// alone the API server keeps an annotation that is already there in step with
// each apply: the deploy itself would copy the new values into it. Field
// ownership convergence takes the annotation away when an imperative kubectl
// left it, but not from an object that opted out of convergence, nor when the
// `kubectl apply` ran under a --field-manager of its own.
//
// Only a stream that holds a Secret costs the read, and only an annotated
// Secret a write.
func dropSecretLastApplied(ctx context.Context, run kubectlRun, namespace, manifests string) error {
	var docs []string
	for _, doc := range splitDocs(manifests) {
		if m, ok := parseDoc(doc); ok && m.Kind == "Secret" && apiGroup(m.APIVersion) == "" && m.Metadata.Name != "" {
			docs = append(docs, doc)
		}
	}
	if len(docs) == 0 {
		return nil
	}
	live, err := readLive(ctx, run, namespace, docs)
	if err != nil {
		return fmt.Errorf("reading the live Secrets to drop kubectl's last-applied annotation: %w", err)
	}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]any{lastAppliedAnnotation: nil}}})
	for _, o := range live {
		md, _ := o.raw["metadata"].(map[string]any)
		annotations, _ := md["annotations"].(map[string]any)
		if _, ok := annotations[lastAppliedAnnotation]; !ok {
			continue
		}
		args := []string{"patch", "secret", o.key.Name, "-n", o.key.Namespace, "--type=merge", "-p", string(patch)}
		if _, stderr, err := run(ctx, args, nil); err != nil && !strings.Contains(string(stderr), "(NotFound)") {
			return fmt.Errorf("drop kubectl's last-applied annotation from %s: %w: %s", o.key, err, strings.TrimSpace(string(stderr)))
		}
	}
	return nil
}
