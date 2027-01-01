# How a database's instances run on a cluster you run
# (pkg/deploy.DatabaseServerSettings): the `server` block of a
# forge.ManagedDatabase.

import regex
import .tiers

_PG_MEMORY_RE: str = r"^[1-9][0-9]*(kB|MB|GB|TB)$"
_PG_DURATION_RE: str = r"^(0|[1-9][0-9]*(ms|s|min|h|d))$"
_PG_LOG_DURATION_RE: str = r"^(-1|0|[1-9][0-9]*(ms|s|min|h|d))$"

schema PostgresParameters:
    """The Postgres settings a database on a cluster you run may change. Each
    attribute is the Postgres setting of the same name; an unset one keeps
    CloudNativePG's default. A memory value is a number with a unit (`256MB`,
    `2GB`), a duration likewise (`250ms`, `30s`, `5min`), and `0` turns a
    timeout off.

        parameters = forge.PostgresParameters {
            max_connections = 100
            shared_buffers = "2GB"
            idle_in_transaction_session_timeout = "5min"
        }

    The list is closed: CloudNativePG owns the settings that run replication,
    archiving and TLS. Changing `max_connections` or `shared_buffers` restarts
    the instances, one at a time."""
    max_connections?: int
    shared_buffers?: str
    effective_cache_size?: str
    work_mem?: str
    maintenance_work_mem?: str
    min_wal_size?: str
    max_wal_size?: str
    max_slot_wal_keep_size?: str
    statement_timeout?: str
    lock_timeout?: str
    idle_in_transaction_session_timeout?: str
    log_min_duration_statement?: str
    random_page_cost?: float
    effective_io_concurrency?: int

    check:
        max_connections == Undefined or max_connections == None or max_connections >= 10, \
            "PostgresParameters.max_connections ${max_connections} must be at least 10"
        all v in [shared_buffers, effective_cache_size, work_mem, maintenance_work_mem, min_wal_size, max_wal_size, max_slot_wal_keep_size] {
            v == Undefined or v == None or regex.match(v, _PG_MEMORY_RE)
        }, "PostgresParameters: a memory or WAL size is a number with a unit (kB, MB, GB or TB), such as \"2GB\""
        all v in [statement_timeout, lock_timeout, idle_in_transaction_session_timeout] {
            v == Undefined or v == None or regex.match(v, _PG_DURATION_RE)
        }, "PostgresParameters: a timeout is a number with a unit (ms, s, min, h or d), such as \"30s\", or \"0\" for none"
        log_min_duration_statement == Undefined or log_min_duration_statement == None or regex.match(log_min_duration_statement, _PG_LOG_DURATION_RE), \
            "PostgresParameters.log_min_duration_statement is a duration (\"250ms\"), \"0\" for every statement, or \"-1\" for none"
        random_page_cost == Undefined or random_page_cost == None or random_page_cost > 0, \
            "PostgresParameters.random_page_cost must be above 0"
        effective_io_concurrency == Undefined or effective_io_concurrency == None or (effective_io_concurrency >= 0 and effective_io_concurrency <= 1000), \
            "PostgresParameters.effective_io_concurrency must be 0..1000"

schema DatabaseCertificate:
    """The server certificate of a database on a cluster you run, issued by a
    cert-manager issuer you already have, instead of the CA CloudNativePG makes
    for each cluster.

        certificate = forge.DatabaseCertificate {issuer = "databases-ca"}

    forge renders a Certificate `<name>-server-tls` for the database's `-rw`,
    `-r` and `-ro` Services, and the Cluster serves it. Clients verify the
    server against `ca.crt` of that Secret, so one issuer gives every database
    the same CA. CloudNativePG keeps issuing the client certificates its
    replication uses.

      * `issuer`: the issuer's name. It must write `ca.crt` into the Secrets
        it issues, as a cert-manager `ca` issuer does; an ACME issuer does not.
      * `issuer_kind`: `ClusterIssuer`, or an `Issuer` in the database's
        namespace.

    On a database that already runs, adding or changing this changes the CA its
    clients must trust."""
    issuer: str
    issuer_kind: "ClusterIssuer" | "Issuer" = "ClusterIssuer"

    check:
        regex.match(issuer, r"^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$"), \
            "DatabaseCertificate.issuer '${issuer}' is not a Kubernetes object name"

schema DatabaseServer:
    """How a forge.ManagedDatabase's instances run on a cluster you run. Set on
    `ManagedDatabase.server`; every attribute is optional, and an unset one
    keeps CloudNativePG's default.

        forge.ManagedDatabase {
            name = "orders"
            spec = {instances = 3, synchronous = {dataDurability = "required"}}
            server = forge.DatabaseServer {
                image = "ghcr.io/cloudnative-pg/postgresql:17.6"
                resources = {cpuRequestMillicores = 2000, memoryRequestBytes = 7516192768}
                storage_class = "fast"
                node_selector = {"pool" = "database"}
                tolerations = [{key = "pool", value = "database", effect = "NoSchedule"}]
                spread = True
                locale = "en_US.UTF8"
                failover_quorum = True
                parameters = forge.PostgresParameters {max_connections = 100}
                certificate = forge.DatabaseCertificate {issuer = "databases-ca"}
            }
        }

      * `image`: the Postgres image (CloudNativePG's imageName), which sets the
        major version. It needs a tag that starts with the version. Without it
        the operator picks its own default, which changes with the operator.
      * `resources`: each instance's CPU and memory, in the units a workload
        uses; an unset limit equals its request. Memory must cover
        `shared_buffers`.
      * `storage_class`, `node_selector`, `tolerations`: where the volumes and
        instances go. A declared pooler follows the node selector and
        tolerations.
      * `spread`: put instances on separate hosts (required) and prefer
        separate zones.
      * `locale`: the collation and character type of the database. Read ONCE,
        when the database is first created; CloudNativePG's default is `C`,
        which sorts text by byte.
      * `failover_quorum`: CloudNativePG promotes a standby only when a quorum
        check says it holds every acknowledged write. Needs `spec.synchronous`.
      * `parameters`: Postgres settings (PostgresParameters).
      * `certificate`: the server certificate comes from your cert-manager
        issuer (DatabaseCertificate). Needs cert-manager in the cluster.

    It describes a cluster you run, so a hosted database refuses it."""
    image?: str
    resources?: tiers.Resources
    storage_class?: str
    node_selector?: {str:str}
    tolerations?: [tiers.Toleration]
    spread: bool = False
    locale?: str
    failover_quorum: bool = False
    parameters?: PostgresParameters
    certificate?: DatabaseCertificate

    check:
        image == Undefined or image == None or regex.match(image, r"^[^\s@]+:[0-9][A-Za-z0-9_.-]*(@sha256:[0-9a-f]{64})?$"), \
            "DatabaseServer.image '${image}' needs a tag that starts with the Postgres version (repository:17.6, optionally @sha256:...): CloudNativePG reads the major version from it"
        locale == Undefined or locale == None or regex.match(locale, r"^[A-Za-z][A-Za-z0-9_.@-]*$"), \
            "DatabaseServer.locale '${locale}' is not a locale name such as \"C\" or \"en_US.UTF8\""

# The declared settings only, under their Postgres names.
_postgres_parameters = lambda p: PostgresParameters -> {str:} {
    {k: v for k, v in {
        "max_connections": p.max_connections
        "shared_buffers": p.shared_buffers
        "effective_cache_size": p.effective_cache_size
        "work_mem": p.work_mem
        "maintenance_work_mem": p.maintenance_work_mem
        "min_wal_size": p.min_wal_size
        "max_wal_size": p.max_wal_size
        "max_slot_wal_keep_size": p.max_slot_wal_keep_size
        "statement_timeout": p.statement_timeout
        "lock_timeout": p.lock_timeout
        "idle_in_transaction_session_timeout": p.idle_in_transaction_session_timeout
        "log_min_duration_statement": p.log_min_duration_statement
        "random_page_cost": p.random_page_cost
        "effective_io_concurrency": p.effective_io_concurrency
    } if v != Undefined and v != None}
}

_database_server_settings = lambda db: any -> {str:} {
    _s = db.server
    _placement = {k: v for k, v in {
        "nodeSelector": _s.node_selector if _s.node_selector else Undefined
        "tolerations": [tiers.toleration_json(t) for t in _s.tolerations] if _s.tolerations else Undefined
        "zoneSpread": True if _s.spread else Undefined
        "storageClass": _s.storage_class if _s.storage_class else Undefined
    } if v != Undefined} if _s else {}
    _server = {k: v for k, v in {
        "image": _s.image if _s.image else Undefined
        "resources": tiers.resources_json(_s.resources) if _s.resources else Undefined
        "locale": _s.locale if _s.locale else Undefined
        "failoverQuorum": True if _s.failover_quorum else Undefined
        "parameters": _postgres_parameters(_s.parameters) if _s.parameters else Undefined
        "certificate": {"issuer": _s.certificate.issuer, "issuerKind": _s.certificate.issuer_kind} if _s.certificate else Undefined
    } if v != Undefined} if _s else {}
    {k: v for k, v in {
        "placement": _placement if _placement else Undefined
        "server": _server if _server else Undefined
    } if v != Undefined}
}
