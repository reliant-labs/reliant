//go:build !windows

// envtest's process package does not compile for windows.

package controller

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/controller/controllertest"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// TestSetupWithManager_RawSources proves SetupOptions.RawSources reaches the
// controller: a GenericEvent sent on a source.Channel from outside the
// cluster enqueues a reconcile of the primary type, for an object no watch
// on the cluster ever reported. Before RawSources, a reconciler that needed
// such a source had to rebuild the ctrl.NewControllerManagedBy chain itself.
//
// Needs the envtest binaries (KUBEBUILDER_ASSETS); skipped without them and
// under -short.
func TestSetupWithManager_RawSources(t *testing.T) {
	if testing.Short() {
		t.Skip("starts kube-apiserver and etcd; runs in task test")
	}
	env := controllertest.New(t)
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("envtest start: %v", err)
	}
	t.Cleanup(func() { _ = env.Stop() })

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{Metrics: metricsserver.Options{BindAddress: "0"}})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}

	requests := make(chan reconcile.Request, 8)
	events := make(chan event.GenericEvent, 1)
	r := &Reconciler[*corev1.ConfigMap]{}
	err = r.SetupWithManager(mgr, &corev1.ConfigMap{},
		reconcile.Func(func(_ context.Context, req reconcile.Request) (reconcile.Result, error) {
			requests <- req
			return reconcile.Result{}, nil
		}),
		SetupOptions{RawSources: []source.Source{source.Channel(events, &handler.EnqueueRequestForObject{})}})
	if err != nil {
		t.Fatalf("SetupWithManager: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select { // done is already drained when the manager stopped early
		case <-done:
		case <-time.After(10 * time.Second):
		}
	})

	// No such ConfigMap exists, so only the channel can produce this request.
	var obj client.Object = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "from-channel"}}
	events <- event.GenericEvent{Object: obj}

	deadline := time.After(30 * time.Second)
	for {
		select {
		case req := <-requests:
			if req.Name == "from-channel" && req.Namespace == "default" {
				return
			}
		case err := <-done:
			t.Fatalf("manager stopped before the raw source's event was reconciled: %v", err)
		case <-deadline:
			t.Fatal("no reconcile of default/from-channel within 30s — SetupOptions.RawSources was not wired to the controller")
		}
	}
}
