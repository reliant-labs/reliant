package controller

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/managedfields"
	applycorev1 "k8s.io/client-go/applyconfigurations/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// Exercise the managed-fields boundary between controller-runtime and client-go.
// Kubernetes 0.38 moved to structured-merge-diff v7; a runtime still using v6
// cannot compile its fake client against it, even if production clients build.
func TestFakeClientManagedFieldsCompatibility(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithTypeConverters(managedfields.NewDeducedTypeConverter()).Build()

	config := applycorev1.ConfigMap("compatibility", "default").
		WithData(map[string]string{"dependency": "compatible"})
	if err := c.Apply(t.Context(), config, client.FieldOwner("compatibility-test")); err != nil {
		t.Fatalf("apply with Kubernetes managed-fields converter: %v", err)
	}

	var got corev1.ConfigMap
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: "default", Name: "compatibility"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Data["dependency"] != "compatible" {
		t.Fatalf("applied data = %v, want dependency=compatible", got.Data)
	}
}
