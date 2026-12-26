package mlcollect

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/reliant-labs/forge/internal/mldiscover"
)

func TestCollectSerializedURLUserinfo(t *testing.T) {
	t.Parallel()
	for _, userinfo := range []string{"opaque-access-token", "opaque%2Daccess%2Dtoken", "opaque-access-token:opaque-password"} {
		t.Run(userinfo, func(t *testing.T) {
			ctx := context.Background()
			f := newFixture(t)
			endpoint := "https://" + userinfo + "@git.example/repo"
			pod := &corev1.Pod{ObjectMeta: meta("default", "url-userinfo"), Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "fetch", Image: "git:1", Command: []string{"git"}, Args: []string{"clone", endpoint}}},
				Volumes:    []corev1.Volume{{Name: "repo", VolumeSource: corev1.VolumeSource{GitRepo: &corev1.GitRepoVolumeSource{Repository: endpoint}}}}, //nolint:staticcheck // deprecated, but a pod can still carry it
			}}
			if _, err := f.kube.CoreV1().Pods("default").Create(ctx, pod, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			cm := &corev1.ConfigMap{ObjectMeta: meta("default", "url-userinfo"), Data: map[string]string{"config.yaml": "endpoint: " + endpoint + "\n"}}
			if _, err := f.kube.CoreV1().ConfigMaps("default").Create(ctx, cm, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			s, err := Collect(ctx, f.clients(), Options{Now: fixedNow, ConfigRefs: func(*mldiscover.Snapshot) []mldiscover.ObjectRef {
				return []mldiscover.ObjectRef{{Namespace: "default", Name: "url-userinfo"}}
			}})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{userinfo, "opaque-access-token", "opaque-password"} {
				if strings.Contains(string(raw), secret) {
					t.Errorf("serialized snapshot retained %q", secret)
				}
			}
			found := false
			for _, p := range s.Pods {
				if p.Name != pod.Name {
					continue
				}
				found = true
				if got := p.Spec.Containers[0].Args[1]; got != "https://git.example/repo" {
					t.Errorf("argv URL = %q", got)
				}
				if got := p.Spec.Volumes[0].GitRepo.Repository; got != "https://git.example/repo" { //nolint:staticcheck // deprecated, but a pod can still carry it
					t.Errorf("repository URL = %q", got)
				}
			}
			if !found || len(s.ConfigMaps) != 1 || !strings.Contains(s.ConfigMaps[0].Data["config.yaml"], "https://git.example/repo") {
				t.Fatal("collection lost pod or ConfigMap endpoint")
			}
		})
	}
}
