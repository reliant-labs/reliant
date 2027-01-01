package forgequery

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"

	"github.com/reliant-labs/forge/pkg/dbgrants"
	"github.com/reliant-labs/forge/pkg/deploy"
)

// fieldManager is what the reader Secrets are created by.
const fieldManager = "forge-query"

// EnsureReader creates, for each ManagedDatabase named, the Secret holding the
// read-only role's password (<database>-forge-ro), which CloudNativePG reads
// to give the role its password and the component mounts to sign in.
//
// It only ever creates. An existing Secret is left as it is, without being
// read: rotating it here would lock out whoever holds the old password, and
// the identity this runs as is granted `create` on Secrets and nothing else.
func EnsureReader(ctx context.Context, kube kubernetes.Interface, dc deploy.Context, databases []string, out io.Writer) error {
	for _, name := range databases {
		var raw [24]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return fmt.Errorf("database %s: generate a password: %w", name, err)
		}
		obj, err := deploy.ReadOnlyRoleSecret(name, hex.EncodeToString(raw[:]), dc)
		if err != nil {
			return fmt.Errorf("database %s: %w", name, err)
		}
		var secret corev1.Secret
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &secret); err != nil {
			return fmt.Errorf("database %s: %w", name, err)
		}
		_, err = kube.CoreV1().Secrets(dc.Namespace).Create(ctx, &secret, metav1.CreateOptions{FieldManager: fieldManager})
		switch {
		case apierrors.IsAlreadyExists(err):
			fmt.Fprintf(out, "%s/%s exists; left as it is\n", dc.Namespace, secret.Name)
		case err != nil:
			// The API server's message can quote the rejected object, and the
			// object holds the password.
			return fmt.Errorf("database %s: create secret %s/%s: %s", name, dc.Namespace, secret.Name, apierrors.ReasonForError(err))
		default:
			fmt.Fprintf(out, "%s/%s created for role %s\n", dc.Namespace, secret.Name, dbgrants.RoleName)
		}
	}
	return nil
}
