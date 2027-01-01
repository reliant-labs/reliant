package deploy

import (
	"fmt"
	"slices"
	"strings"
)

// DatabaseOwner is the role that owns a database on a cluster you run. A zero
// field keeps the default: the derived role, and the "<name>-app" Secret
// CloudNativePG generates.
type DatabaseOwner struct {
	// Role owns the database. A database restored by spec.restore holds its
	// source's data, so it names the source's role.
	Role string `json:"role,omitempty"`

	// CredentialSecret names a kubernetes.io/basic-auth Secret in the
	// database's namespace whose username is the role. CloudNativePG takes
	// the owner's password from it instead of generating one.
	CredentialSecret string `json:"credentialSecret,omitempty"`
}

// DatabaseRole is a role CloudNativePG keeps beside the owner. It is never a
// superuser and cannot create roles or databases.
type DatabaseRole struct {
	Name string `json:"name"`

	// PasswordSecret names a kubernetes.io/basic-auth Secret in the
	// database's namespace. Empty renders a role that cannot log in.
	PasswordSecret string `json:"passwordSecret,omitempty"`

	// InRoles are the roles this one is a member of.
	InRoles []string `json:"inRoles,omitempty"`

	// ConnectionLimit caps the role's sessions. Nil is unlimited.
	ConnectionLimit *int32 `json:"connectionLimit,omitempty"`
}

// DatabaseRoleSettings is who owns a database on a cluster you run, and what
// other roles it has.
type DatabaseRoleSettings struct {
	Owner *DatabaseOwner `json:"owner,omitempty"`
	Roles []DatabaseRole `json:"roles,omitempty"`
}

func (s DatabaseRoleSettings) apply(ctx *Context) {
	if s.Owner != nil {
		ctx.DatabaseOwner = s.Owner
	}
	if len(s.Roles) > 0 {
		ctx.DatabaseRoles = s.Roles
	}
}

// applyDatabaseRoles writes the declared owner into the Cluster's bootstrap,
// initdb or recovery, and appends the declared roles to the ones forge manages.
func applyDatabaseRoles(clusterSpec map[string]any, owner *DatabaseOwner, roles []DatabaseRole) error {
	bootstrap, _ := clusterSpec["bootstrap"].(map[string]any)
	ownerName := ""
	for _, method := range []string{"initdb", "recovery"} {
		b, ok := bootstrap[method].(map[string]any)
		if !ok {
			continue
		}
		if owner != nil && owner.Role != "" {
			if err := checkDatabaseRoleName(owner.Role); err != nil {
				return err
			}
			b["owner"] = owner.Role
		}
		if owner != nil && owner.CredentialSecret != "" {
			b["secret"] = map[string]any{"name": owner.CredentialSecret}
		}
		ownerName, _ = b["owner"].(string)
	}
	if len(roles) == 0 {
		return nil
	}
	managed, ok := clusterSpec["managed"].(map[string]any)
	if !ok {
		managed = map[string]any{}
		clusterSpec["managed"] = managed
	}
	entries, _ := managed["roles"].([]any)
	taken := []string{ownerName}
	for _, r := range roles {
		if err := checkDatabaseRoleName(r.Name); err != nil {
			return err
		}
		if slices.Contains(taken, r.Name) {
			return fmt.Errorf("role %q is declared twice, or is the owner", r.Name)
		}
		taken = append(taken, r.Name)
		entries = append(entries, databaseRole(r))
	}
	managed["roles"] = entries
	return nil
}

// checkDatabaseRoleName refuses the roles Postgres, CloudNativePG and forge
// keep for themselves: a declaration naming one would rewrite it.
func checkDatabaseRoleName(name string) error {
	if name == "" || name == "postgres" || name == "streaming_replica" ||
		strings.HasPrefix(name, "pg_") || strings.HasPrefix(name, "cnpg_") || strings.HasPrefix(name, "forge_") {
		return fmt.Errorf("role %q is reserved or empty", name)
	}
	return nil
}

// databaseRole is the CNPG managed-role entry of a declared role. Every
// privilege is written false, so CloudNativePG also removes one granted by
// hand.
func databaseRole(r DatabaseRole) map[string]any {
	role := map[string]any{
		"name":        r.Name,
		"ensure":      "present",
		"login":       r.PasswordSecret != "",
		"superuser":   false,
		"createdb":    false,
		"createrole":  false,
		"replication": false,
		"bypassrls":   false,
	}
	if r.PasswordSecret != "" {
		role["passwordSecret"] = map[string]any{"name": r.PasswordSecret}
	} else {
		role["disablePassword"] = true
	}
	if len(r.InRoles) > 0 {
		in := make([]any, 0, len(r.InRoles))
		for _, name := range r.InRoles {
			in = append(in, name)
		}
		role["inRoles"] = in
	}
	if r.ConnectionLimit != nil {
		role["connectionLimit"] = int64(*r.ConnectionLimit)
	}
	return role
}
