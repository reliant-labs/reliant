package deploy

import (
	"reflect"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// TestRestrictedRendersSidecars: a sidecar, plain or native, renders under
// Restricted with the main container's hardening, and its ports reach no
// Service or ingress rule.
func TestRestrictedRendersSidecars(t *testing.T) {
	ws := restrictedSet()
	ws[1].Spec.Sidecars = []v1alpha1.Container{
		{Name: "proxy", Image: "ghcr.io/a/proxy:v1", Ports: []v1alpha1.Port{{Name: "admin", Port: 9000}}},
		{Name: "shipper", Image: "ghcr.io/a/shipper:v1", Native: true},
	}
	objs, err := RenderWorkloads(ws, v1alpha1.ProfileRestricted, ctx)
	if err != nil {
		t.Fatalf("Restricted refused sidecars: %v", err)
	}
	var dep *appsv1.Deployment
	for _, o := range objs {
		switch o.GetKind() {
		case "Deployment":
			if o.GetName() == ws[1].Name {
				dep = &appsv1.Deployment{}
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, dep); err != nil {
					t.Fatal(err)
				}
			}
		case "Service":
			var svc corev1.Service
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &svc); err != nil {
				t.Fatal(err)
			}
			for _, p := range svc.Spec.Ports {
				if p.Port == 9000 {
					t.Errorf("Service %s routes the sidecar's container port", svc.Name)
				}
			}
		case "NetworkPolicy":
			var np networkingv1.NetworkPolicy
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &np); err != nil {
				t.Fatal(err)
			}
			for _, r := range np.Spec.Ingress {
				for _, p := range r.Ports {
					if p.Port != nil && p.Port.IntValue() == 9000 {
						t.Errorf("NetworkPolicy %s admits the sidecar's container port", np.Name)
					}
				}
			}
		}
	}
	if dep == nil {
		t.Fatalf("no Deployment for %s", ws[1].Name)
	}
	pod := dep.Spec.Template.Spec
	if len(pod.Containers) != 2 || pod.Containers[1].Name != "proxy" {
		t.Fatalf("containers = %+v, want the main one and the plain sidecar", pod.Containers)
	}
	var native *corev1.Container
	for i := range pod.InitContainers {
		if pod.InitContainers[i].Name == "shipper" {
			native = &pod.InitContainers[i]
		}
	}
	if native == nil || native.RestartPolicy == nil || *native.RestartPolicy != corev1.ContainerRestartPolicyAlways {
		t.Fatalf("native sidecar not rendered as a restartPolicy Always initContainer: %+v", pod.InitContainers)
	}
	for _, c := range []corev1.Container{pod.Containers[1], *native} {
		if !reflect.DeepEqual(c.SecurityContext, pod.Containers[0].SecurityContext) {
			t.Errorf("%s securityContext %+v differs from the main container's", c.Name, c.SecurityContext)
		}
	}
}
