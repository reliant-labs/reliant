package grantwriter

import (
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/secretaccess"
)

// What the store must hold for the writer to run: its own ACL policy, on a role
// bound to its service account, and one login role per caller.

// PolicyName is the writer's own policy. It is not env-*, so the writer cannot
// rewrite it.
const PolicyName = "forge-grant-writer"

// StorePolicy is the writer's own ACL policy: env-* policies and jwt-* mounts,
// and nothing under any KV mount. On the reader mount (the store's own) it may
// only manage env-* roles, and it may do nothing at all on the other reserved
// clusters' mounts.
//
// OpenBao honours "*" only at the end of a path and applies the most specific
// matching rule, so each exception is a longer rule rather than a pattern.
func StorePolicy(readerMount string, reservedClusters []string) secretaccess.Policy {
	crud := []string{"create", "read", "update", "delete"}
	list := []string{"list"}
	deny := []string{"deny"}
	rules := []secretaccess.Rule{
		{Path: "sys/auth", Capabilities: []string{"read"}},
		{Path: "sys/auth/" + secretaccess.MountPrefix + "*", Capabilities: []string{"create", "update", "delete", "sudo"}},
		{Path: "auth/" + secretaccess.MountPrefix + "*", Capabilities: []string{"create", "read", "update", "delete", "list"}},
		{Path: "sys/policies/acl", Capabilities: list},
		{Path: "sys/policies/acl/", Capabilities: list},
		{Path: "sys/policies/acl/env-*", Capabilities: crud},

		{Path: "auth/" + readerMount + "/*", Capabilities: deny},
		{Path: "auth/" + readerMount + "/role", Capabilities: list},
		{Path: "auth/" + readerMount + "/role/", Capabilities: list},
		{Path: "auth/" + readerMount + "/role/env-*", Capabilities: crud},
		{Path: "sys/auth/" + readerMount, Capabilities: deny},
		{Path: "sys/auth/" + readerMount + "/*", Capabilities: deny},
	}
	for _, id := range reservedClusters {
		mount := secretaccess.MountName(id)
		if mount == readerMount {
			continue
		}
		rules = append(rules,
			secretaccess.Rule{Path: "auth/" + mount + "/*", Capabilities: deny},
			secretaccess.Rule{Path: "sys/auth/" + mount, Capabilities: deny},
			secretaccess.Rule{Path: "sys/auth/" + mount + "/*", Capabilities: deny},
		)
	}
	slices.SortFunc(rules, func(a, b secretaccess.Rule) int { return strings.Compare(a.Path, b.Path) })
	return secretaccess.Policy{Name: PolicyName, Rules: rules}
}

// CallerRole is the body of a caller's login role on the reader mount. It
// carries no policy: logging in to it proves who the caller is and nothing
// more, which lets the writer check a token with no Kubernetes rights.
func CallerRole(audience, subject string) map[string]any {
	return map[string]any{
		"role_type":       "jwt",
		"user_claim":      "sub",
		"bound_audiences": []string{audience},
		"bound_subject":   subject,
		"token_policies":  []string{},
		"token_type":      secretaccess.TokenType,
		"token_ttl":       60,
		"token_max_ttl":   60,
	}
}
