package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// batchedKubectl answers the three ownership reads from the objects each call
// names, as kubectl does. Every object has an ownerless scratch volume.
type batchedKubectl struct {
	mu      sync.Mutex
	sizes   map[string][]int // verb -> objects per call
	running int
	peak    int
	overlap chan struct{} // closed once two calls ran at once
	badName string        // a dry-run apply that includes it fails
	badGet  string        // a get that includes it fails
	patched []string
}

func (f *batchedKubectl) run(_ context.Context, args []string, stdin []byte) ([]byte, []byte, error) {
	var names []string
	if args[0] == "get" {
		for _, doc := range splitDocs(string(stdin)) {
			if m, ok := parseDoc(doc); ok {
				names = append(names, m.Metadata.Name)
			}
		}
	} else {
		var in struct {
			Metadata struct{ Name string }
			Items    []struct{ Metadata struct{ Name string } }
		}
		if err := json.Unmarshal(stdin, &in); err != nil {
			return nil, []byte(err.Error()), err
		}
		if in.Metadata.Name != "" {
			names = append(names, in.Metadata.Name)
		}
		for _, it := range in.Items {
			names = append(names, it.Metadata.Name)
		}
	}
	f.mu.Lock()
	f.sizes[args[0]] = append(f.sizes[args[0]], len(names))
	f.running++
	f.peak = max(f.peak, f.running)
	if f.running == 2 {
		select {
		case <-f.overlap:
		default:
			close(f.overlap)
		}
	}
	if args[0] == "patch" {
		f.patched = append(f.patched, names...)
	}
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.running--; f.mu.Unlock() }()
	if len(names) > 1 {
		<-f.overlap // two batches of the first read must be running together
	}

	volumes := []string{"tmp", "scratch"}
	for _, n := range names {
		if args[0] == "get" && n == f.badGet {
			return nil, []byte("Unable to connect to the server: i/o timeout"), errors.New("exit status 1")
		}
	}
	manager, fields := "kubectl", `{"f:spec":{"f:template":{"f:spec":{"f:volumes":{"k:{\"name\":\"tmp\"}":{".":{},"f:name":{},"f:emptyDir":{}}}}}}}`
	switch args[0] {
	case "patch":
		return nil, nil, nil
	case "replace":
		volumes = volumes[:1]
	case "apply":
		for _, n := range names {
			if n == f.badName {
				return nil, []byte("refused"), errors.New("exit status 1")
			}
		}
		manager = ownershipProbeManager
		fields = `{"f:spec":{"f:template":{"f:spec":{"f:volumes":{"k:{\"name\":\"tmp\"}":{".":{},"f:name":{},"f:emptyDir":{}},"k:{\"name\":\"scratch\"}":{".":{},"f:name":{},"f:emptyDir":{}}}}}}}`
	}
	var items []any
	for _, n := range names {
		items = append(items, map[string]any{"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]any{"name": n, "namespace": "prod", "resourceVersion": "1", "managedFields": []any{
				map[string]any{"manager": manager, "operation": "Apply", "apiVersion": "apps/v1", "fieldsType": "FieldsV1", "fieldsV1": json.RawMessage(fields)}}},
			"spec": podTemplate(volumes...)})
	}
	b, err := json.Marshal(map[string]any{"kind": "List", "items": items})
	return b, nil, err
}

// A large stream is read in batches side by side. Every object is still
// judged, claims are written in the stream's order, and an object the server
// refuses costs its batch a second read and only itself the answer.
func TestConvergeFieldOwnership_ReadsALargeStreamInBatches(t *testing.T) {
	const objects = 4*ownershipBatch + 3
	var docs, want []string
	for i := range objects {
		name := fmt.Sprintf("app-%03d", i)
		docs = append(docs, strings.Replace(adminServerDoc, "admin-server", name, 1))
		if i != 30 {
			want = append(want, name)
		}
	}
	f := &batchedKubectl{sizes: map[string][]int{}, overlap: make(chan struct{}), badName: "app-030"}
	var out bytes.Buffer
	if err := convergeFieldOwnership(t.Context(), f.run, "prod", strings.Join(docs, docDelimiter), &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.patched, " "); got != strings.Join(want, " ") {
		t.Errorf("claimed, in order:\n%s\nwant\n%s", got, strings.Join(want, " "))
	}
	if n := strings.Count(out.String(), "forge takes back 1 field(s)"); n != len(want) {
		t.Errorf("reported %d claims, want %d:\n%s", n, len(want), out.String())
	}
	if !strings.Contains(out.String(), "Deployment/prod/app-030 failed, so their ownerless fields were not checked") {
		t.Errorf("the object that could not be read is not named:\n%s", out.String())
	}
	if f.peak < 2 || f.peak > max(ownershipReaders, 8) {
		t.Errorf("%d calls ran at once", f.peak)
	}
	// 5 batches for each read; the refused one again, object by object.
	for verb, calls := range map[string]int{"get": 5, "apply": 5 + ownershipBatch, "replace": 5} {
		if got := f.sizes[verb]; len(got) != calls {
			t.Errorf("%s: %d calls %v, want %d", verb, len(got), got, calls)
		}
		for _, n := range f.sizes[verb] {
			if n > ownershipBatch {
				t.Errorf("%s read %d objects in one call, want at most %d", verb, n, ownershipBatch)
			}
		}
	}
}

// One failed get among several stops the apply: its objects are unread, not
// converged.
func TestConvergeFieldOwnership_OneFailedBatchFailsTheRead(t *testing.T) {
	var docs []string
	for i := range 3 * ownershipBatch {
		docs = append(docs, strings.Replace(adminServerDoc, "admin-server", fmt.Sprintf("app-%03d", i), 1))
	}
	f := &batchedKubectl{sizes: map[string][]int{}, overlap: make(chan struct{}), badGet: "app-030"}
	err := convergeFieldOwnership(t.Context(), f.run, "prod", strings.Join(docs, docDelimiter), nil)
	if err == nil || !strings.Contains(err.Error(), "i/o timeout") {
		t.Fatalf("error = %v, want the failed read's", err)
	}
	if len(f.patched) > 0 || len(f.sizes["apply"]) > 0 {
		t.Errorf("went on after a failed read: %v", f.sizes)
	}
}
