# The owner and roles of a database on a cluster you run
# (pkg/deploy.DatabaseRoleSettings): the `owner` and `roles` of a
# forge.ManagedDatabase, and the ExternalSecrets their stored passwords need.

import regex

# A Postgres role name that is also, hyphenated, a Kubernetes name.
_DB_ROLE_RE: str = r"^[a-z]([a-z0-9_]{0,61}[a-z0-9])?$"
# Postgres's, CloudNativePG's and forge's own roles.
_DB_ROLE_RESERVED_RE: str = r"^(postgres|streaming_replica|pg_.*|cnpg_.*|forge_.*)$"

_database_role_ok = lambda role: str -> bool {
    regex.match(role, _DB_ROLE_RE) and not regex.match(role, _DB_ROLE_RESERVED_RE)
}

schema DatabaseOwner:
    """The owner role of a forge.ManagedDatabase on a cluster you run. Set on
    `ManagedDatabase.owner`.

        forge.ManagedDatabase {
            name = "orders"
            namespace = "data"
            owner = forge.DatabaseOwner {
                role = "orders"
                credential = forge.StoreCredential {store = forge.OpenBaoStore {}, password = "ORDERS_DB_PASSWORD", pin = 1}
                namespaces = ["shop"]
            }
        }

      * `role`: the role that owns the database, default `<name>_app` (hyphens
        folded). Set it when the database is created: changing it later renames
        nothing. A database restored with `spec.restore` holds its source's
        data, so declare the source's role.
      * `credential`: the password, named in your secret store (you write it
        there). forge renders an ExternalSecret `<name>-app` and CloudNativePG
        takes the password from it, and applies it again when it changes,
        instead of generating one.
      * `namespaces`: other namespaces that get the same Secret, for clients
        outside the database's own. It needs `credential`.

    The Secret is `kubernetes.io/basic-auth` with the keys a forge.DatabaseRef
    reads (uri, host, port, dbname, username, password); host is the
    database's read-write Service, qualified by its namespace."""
    role?: str
    credential?: StoreCredential
    namespaces: [str] = []

    check:
        role == Undefined or role == None or _database_role_ok(role), \
            "DatabaseOwner.role '${role}' must be lower-case letters, digits and _, starting with a letter, and not postgres, streaming_replica, pg_*, cnpg_* or forge_*"
        credential or len(namespaces) == 0, \
            "DatabaseOwner.namespaces copies the credential Secret, and a password CloudNativePG generates cannot be copied: declare `credential`"

schema DatabaseRole:
    """A further role of a forge.ManagedDatabase on a cluster you run, kept by
    CloudNativePG as declared. It is never a superuser and cannot create roles
    or databases. What it may read or write is what your migrations grant it.

        roles = [
            forge.DatabaseRole {name = "readers"}    # a group role: no login
            forge.DatabaseRole {
                name = "reporting"
                member_of = ["readers"]
                connection_limit = 5
                credential = forge.StoreCredential {store = forge.OpenBaoStore {}, password = "REPORTING_DB_PASSWORD"}
            }
        ]

      * `credential`: with it the role logs in with that password, synced into
        the Secret `<database>-role-<role>` (`_` written as `-`); without it
        the role cannot log in.
      * `namespaces`: other namespaces that get the same Secret.
      * `member_of`: roles this one is a member of.
      * `connection_limit`: the most sessions it may hold at once.

    Removing a role from the list leaves it in the database as it was. To
    stop it logging in, first remove its `credential` and deploy; to drop it,
    run DROP ROLE as the superuser on the primary instance (the owner role
    cannot: it has no CREATEROLE)."""
    name: str
    credential?: StoreCredential
    namespaces: [str] = []
    member_of: [str] = []
    connection_limit?: int

    check:
        _database_role_ok(name), \
            "DatabaseRole.name '${name}' must be lower-case letters, digits and _, starting with a letter, and not postgres, streaming_replica, pg_*, cnpg_* or forge_*"
        all r in member_of {
            regex.match(r, _DB_ROLE_RE) or r.startswith("pg_")
        }, "DatabaseRole '${name}'.member_of names a role that is not a Postgres role name"
        credential or len(namespaces) == 0, \
            "DatabaseRole '${name}'.namespaces copies the credential Secret, and a role with no `credential` has none"
        connection_limit == Undefined or connection_limit == None or connection_limit >= 1, \
            "DatabaseRole '${name}'.connection_limit must be at least 1"

_database_owner_secret = lambda database: str -> str {
    database + "-app"
}

_database_role_secret = lambda database: str, role: str -> str {
    "${database}-role-${role.replace('_', '-')}"
}

# The owner role pkg/deploy ManagedDatabaseIdentifiers derives.
_default_owner_role = lambda db: any -> str {
    _source = db.spec.restore.sourceDatabase if db.spec.restore and db.spec.restore.sourceDatabase else db.name
    _source.replace("-", "_") + "_app"
}

_database_role_settings = lambda db: any -> {str:} {
    _owner = {k: v for k, v in {
        "role": db.owner.role if db.owner and db.owner.role else Undefined
        "credentialSecret": _database_owner_secret(db.name) if db.owner and db.owner.credential else Undefined
    } if v != Undefined} if db.owner else {}
    _roles = [{k: v for k, v in {
        "name": r.name
        "passwordSecret": _database_role_secret(db.name, r.name) if r.credential else Undefined
        "inRoles": r.member_of if r.member_of else Undefined
        "connectionLimit": r.connection_limit if r.connection_limit else Undefined
    } if v != Undefined} for r in db.roles]
    {k: v for k, v in {
        "owner": _owner if _owner else Undefined
        "roles": _roles if _roles else Undefined
    } if v != Undefined}
}

# One ExternalSecret per namespace that needs a stored password: the database's
# own, which CloudNativePG reads it from, and each client namespace.
_database_login_secrets = lambda b: any, db: any, role: str, secret: str, credential: any, extra: [str] -> [any] {
    _r = _render_database(db, b)
    assert _r.cluster, "ManagedDatabase '${db.name}' declares a credential but no cluster to sync it to: bind `runtime = forge.OnCluster {target = ...}` on it"
    # A restored database keeps its source's name.
    _source = db.spec.restore.sourceDatabase if db.spec.restore and db.spec.restore.sourceDatabase else db.name
    _database = _source.replace("-", "_")
    _host = "${db.name}-rw.${_r.namespace}"
    [ExternalSecret {
        name = secret
        namespace = n
        keys = ["dbname", "host", "password", "port", "uri", "username"]
        reason = "password of role ${role} on database ${db.name} (CloudNativePG and its clients)"
        source = StoreSource {
            store = credential.store
            data = {"password" = credential.password}
            pin = {"${credential.password}" = credential.pin} if credential.pin else {}
            refresh = credential.refresh
            cluster = _r.cluster
            templates = {
                "dbname" = _database
                "host" = _host
                "port" = "5432"
                "uri" = "postgresql://${role}:{{ .password | urlquery | replace \"+\" \"%20\" }}@${_host}:5432/${_database}"
                "username" = role
            }
            secret_type = "kubernetes.io/basic-auth"
            labels = {"cnpg.io/reload" = "true"}
        }
    } for n in sorted({x: 0 for x in [_r.namespace] + extra})]
}

_managed_database_secrets = lambda b: any -> [any] {
    _owners = [s for db in b.databases if db.owner and db.owner.credential for s in _database_login_secrets(b, db, db.owner.role or _default_owner_role(db), _database_owner_secret(db.name), db.owner.credential, db.owner.namespaces)]
    _roles = [s for db in b.databases for r in db.roles if r.credential for s in _database_login_secrets(b, db, r.name, _database_role_secret(db.name, r.name), r.credential, r.namespaces)]
    _owners + _roles
}
