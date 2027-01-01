package forgequery

import (
	"context"
	"errors"
	"fmt"
	"strings"

	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/reliant-labs/forge/pkg/queryapi"
)

// credentialIDExtra is where TokenReview reports the token's id, the value the
// cluster's audit log records when the token was minted
// (authentication.kubernetes.io/issued-credential-id). It ties a query to
// whoever asked for the token.
const credentialIDExtra = "authentication.kubernetes.io/credential-id"

// errUnauthenticated is a token the API server did not accept for this
// component.
var errUnauthenticated = errors.New("the token was not accepted")

// identity is an authenticated caller.
type identity struct {
	user authnv1.UserInfo
}

func (i identity) credentialID() string {
	return strings.Join(i.user.Extra[credentialIDExtra], ",")
}

// authenticate asks the API server whose token this is, and that it was minted
// for this component's audience.
func authenticate(ctx context.Context, kube kubernetes.Interface, token, audience string) (identity, error) {
	out, err := kube.AuthenticationV1().TokenReviews().Create(ctx, &authnv1.TokenReview{
		Spec: authnv1.TokenReviewSpec{Token: token, Audiences: []string{audience}},
	}, metav1.CreateOptions{})
	if err != nil {
		return identity{}, fmt.Errorf("token review: %w", err)
	}
	if !out.Status.Authenticated || out.Status.User.Username == "" {
		return identity{}, errUnauthenticated
	}
	// An API server that ignores spec.audiences answers authenticated with no
	// audiences: the token is then not known to be for us.
	for _, a := range out.Status.Audiences {
		if a == audience {
			return identity{user: out.Status.User}, nil
		}
	}
	return identity{}, errUnauthenticated
}

// authorize asks RBAC whether who may verb the env, in namespace.
func authorize(ctx context.Context, kube kubernetes.Interface, who identity, verb, namespace, env string) (bool, error) {
	extra := make(map[string]authzv1.ExtraValue, len(who.user.Extra))
	for k, v := range who.user.Extra {
		extra[k] = authzv1.ExtraValue(v)
	}
	out, err := kube.AuthorizationV1().SubjectAccessReviews().Create(ctx, &authzv1.SubjectAccessReview{
		Spec: authzv1.SubjectAccessReviewSpec{
			User:   who.user.Username,
			UID:    who.user.UID,
			Groups: who.user.Groups,
			Extra:  extra,
			ResourceAttributes: &authzv1.ResourceAttributes{
				Namespace: namespace,
				Group:     queryapi.APIGroup,
				Resource:  queryapi.Resource,
				Name:      env,
				Verb:      verb,
			},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		return false, fmt.Errorf("access review: %w", err)
	}
	return out.Status.Allowed && !out.Status.Denied, nil
}

// memberOf names the declared member whose ServiceAccount in namespace
// username is. ok is false for every other identity.
func memberOf(c Config, namespace, username string) (string, Member, bool) {
	name, ok := strings.CutPrefix(username, "system:serviceaccount:"+namespace+":"+queryapi.MemberServiceAccountPrefix)
	if !ok {
		return "", Member{}, false
	}
	m, ok := c.Members[name]
	return name, m, ok
}
