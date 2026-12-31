---
name: external
description: Query a database forge does not run (Cloud SQL, RDS, behind a pooler) with forge.ExternalDatabase — the port-forward route, provisioning and rolling back its forge_ro role, and query_via = "control_plane" so the env's control plane enforces the grant and audit and forge reads no Secret.
keywords:
  - external database query
  - query cloud sql
  - query_via control plane
---

# Querying a database forge does not run

The query itself (guard, caps, policy, output, exit codes) is `db/query`.

## A database forge does not run: `forge.ExternalDatabase`

Cloud SQL, RDS, a database behind a pooler: forge renders nothing for it, but declaring it on the env (`Bundle.external_databases`) gives `forge db query` a route to it, on a real env too. Declaring it is the opt-in:

```kcl
external_databases = [forge.ExternalDatabase {
    name = "ledger"
    service = "pgbouncer"           # the in-cluster Service in front of it (its 5432, or its only port)
    database = "ledger_prod"        # the database, or the pooler's pool, to open
    username = "ledger_ro"          # make it a read-only role
    password_secret = "ledger-ro"   # a Secret in the namespace; key `password_key` (default "password")
}]
```

```bash
forge db query prod "select count(*) from entries" --database ledger --confirm-env prod --reason "ISS-7f3a"
```

- **Where**: `runtime = forge.OnCluster {target}` names the cluster (kube context) and namespace of `service`; unset, the env's primary cluster target (`namespace` overrides it).
- **Transport**: the same pods/portforward stream as a ManagedDatabase's, with your kube context (`pods/portforward` create, `endpointslices` list, `secrets` get on `password_secret`). A port-forward enters the pod, so the service's NetworkPolicy does not stand in the way. No `--workload` is needed: `--database` names it, or it is the env's only database.
- **Policy** is the env's `data_access`, as everywhere: a real env is `audited`, judged before the password Secret is read.
- **Read-only**: every statement runs in a READ ONLY transaction Postgres enforces, so a write is refused even from a role that may write. On a real env forge checks the role (`db/query`, "The read-only role"): a `username` that can write is refused. Point `username` at `forge_ro` and it is also what keeps a query from reading `forge:secret` columns. The migrator creates `forge_ro` NOLOGIN on every run whose migrating role may create roles, and converges its generated column grants (`db/grants/readonly/`), so the role and its grants already exist on the external database. What stays yours is its login: `ALTER ROLE forge_ro LOGIN PASSWORD … CONNECTION LIMIT …` from a deploy step, the password in `password_secret`, and an entry in the pooler's user list.
- **TLS** is `sslmode`: `require` (default: encrypted, not verified, since the tunnel ends at a pod) or `disable`. `--addr` does not apply.

### Checking `forge_ro` after the first migration, and undoing it

The migration log says what the run did: `read-only role created (NOLOGIN) and its grants applied` (it created the role), `read-only grants applied` (the role already existed and was left as it was), or `read-only role not provisioned … may not create it` (the migrating role lacks CREATEROLE: nothing was created or granted). Then check the catalog, connected to the external database as an administrator:

```sql
-- The role: a created one is rolcanlogin = false, rolinherit = false, and no superuser, createrole, createdb, replication or bypassrls.
-- A role that existed before keeps exactly the attributes it had: compare with what you recorded before the deploy.
SELECT rolname, rolcanlogin, rolinherit, rolsuper, rolcreaterole, rolcreatedb, rolreplication, rolbypassrls, rolconnlimit
  FROM pg_roles WHERE rolname = 'forge_ro';

-- Its privileges: column SELECT only, and no write, no table-level grant, no sequence.
SELECT table_schema, table_name, privilege_type, count(*) AS columns
  FROM information_schema.column_privileges WHERE grantee = 'forge_ro' GROUP BY 1, 2, 3 ORDER BY 1, 2;
SELECT table_schema, table_name, privilege_type
  FROM information_schema.table_privileges WHERE grantee = 'forge_ro';   -- expect no rows
SELECT has_column_privilege('forge_ro', '<table>', '<secret column>', 'SELECT');  -- expect false for every forge:secret column
```

Once the deploy has given the role LOGIN, check the boundary as the reader itself, through `forge db query`: `select count(*) from <table>` answers, `select <secret column> from <table>` is refused (`permission_denied`, exit 1), and `delete from <table>` is refused (read-only, exit 1).

**Undoing it.** A NOLOGIN role with column SELECT grants lets nobody in, so leaving it is safe; while this release migrates the database, a dropped `forge_ro` is created again on the next run. In order, as far as you need to go:

1. **Stop reading as it**: `ALTER ROLE forge_ro NOLOGIN;` then end its sessions with `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = 'forge_ro';`, and remove it from the pooler's user list and `password_secret`. Nothing forge runs logs in as `forge_ro`, so the application is unaffected.
2. **Stop forge creating it**: run the migrations as a role without CREATEROLE (the run then reports the role missing and applies no grants), or pin the previous forge release, which applies grants only to a `forge_ro` that already exists.
3. **Revoke its privileges, never its objects.** Do not run `DROP OWNED BY forge_ro`: it drops every object the role owns, data included, not only its grants, and a `forge_ro` the run adopted (the log said `read-only grants applied`) is whatever role was there before and may own tables. Revoke instead, in your database, connected as the owner of its tables, for each schema the grants cover: `REVOKE ALL ON ALL TABLES IN SCHEMA <schema> FROM forge_ro; REVOKE ALL ON ALL SEQUENCES IN SCHEMA <schema> FROM forge_ro; REVOKE ALL ON SCHEMA <schema> FROM forge_ro;` (a table-level REVOKE removes its column grants too). If the role was adopted, the run's grants replaced the ones it had in this database: re-grant what you recorded before the deploy, and stop here.
4. **Drop it** only when the run created it (the log said `read-only role created`). A role is cluster-wide, and on a shared instance another database may grant to it too (another forge project's migrations do). First check it owns nothing anywhere: `SELECT d.datname, s.classid::regclass, s.objid FROM pg_shdepend s LEFT JOIN pg_database d ON d.oid = s.dbid WHERE s.refobjid = 'forge_ro'::regrole AND s.deptype = 'o';` must return no rows; if it returns any, keep the role and stop at step 3. Then find every database that still grants to it: `SELECT DISTINCT d.datname FROM pg_shdepend s JOIN pg_database d ON d.oid = s.dbid WHERE s.refobjid = 'forge_ro'::regrole;`. If another database still needs it, stop at step 3. Otherwise revoke as in step 3 in each of them, then `DROP ROLE forge_ro;` once. `DROP ROLE` refuses while the role still owns an object or holds a privilege anywhere, so it cannot take data with it.

## A server route (`query_via`)

A port-forward reads the password Secret with your kube context, so the `data_access` policy and the audit record are only this machine's word. When the env's control plane serves the database itself, declare that and forge asks it instead:

```kcl
control_plane = forge.ControlPlane {}
external_databases = [forge.ExternalDatabase {
    name = "ledger"
    # ...the route as above...
    reach = "direct"
    query_via = "control_plane"   # default: "port_forward"
}]
```

- `AppDatabaseService.QueryDatabase` checks the `db:query` grant, `--confirm-env` and `--reason` against the env's **recorded** policy and writes the audit log. You need no kube access and forge reads no Secret. Exit codes and `--json` are a hosted env's (`scope.transport` is `"control-plane"`).
- forge **never falls back** to the port-forward: a refusal or an unreachable control plane is the answer. `--addr` is refused (exit 1).
- Declare it only for a control plane that serves this database: it must have the deployed release's shape, be able to dial it (`reach`) and be configured to use its credential. Otherwise every query is refused with the control plane's reason.
- Without `query_via`, a real env's query still runs from your machine and says on stderr that the grant is not checked and the audit record is local.

## The forge query component (`data_access.component`)

A small Deployment in the env's cluster that holds the database credentials and runs the queries, so no caller needs a Secret or a port-forward. Opt-in; it serves every database of the env that runs on a cluster, and they must share one namespace.

```kcl
data_access = forge.DataAccess {
    component = forge.QueryComponent {
        members = {ana = forge.KubeSubject {kind = "User", name = "ana@acme.test"}}   # only without a control_plane
    }
}
external_databases = [forge.ExternalDatabase {
    name = "ledger", host = "ledger.abc.eu-west-1.rds.amazonaws.com"   # or service = "pgbouncer"
    database = "ledger", username = "ledger_ro", sslmode = "verify-full", ca_configmap = "rds-ca", ca_key = "ca.pem"
    credential = forge.StoreCredential {store = forge.OpenBaoStore {}, password = "LEDGER_RO_PASSWORD", pin = 1}
}]
```

- `credential` renders an ExternalSecret, so the value is only in the store and the component's pod. `host` needs the component.
- The component enforces the env's `db_query` policy, refuses a role that can write, and logs a start and an end line per query with the caller.
- Who may query is Kubernetes access: verb `dbquery` on `environments.query.forge.dev`. forge renders it per member (a ServiceAccount `dbquery-<member>`) and per `delegates` entry.
- **With a `control_plane`** the component is not for `forge db query`: that asks the control plane, whose `db:query` grant decides and which does not call the component yet. The render refuses the component there unless you name its `image`, and then warns: only its `delegates` can query through it.
- A `ManagedDatabase` needs nothing declared: unless the env declares `<db>-forge-ro`, a post-rollout Job (`forge-query ensure-reader`) creates it, under an identity that may only create that Secret. If you delete the Secret, delete the Job and redeploy.
- Applying the component needs a cluster admin once (Kubernetes 1.30+): it binds `system:auth-delegator` and adds an admission policy.
- **Querying it:** the same `forge db query <env> "<sql>" --confirm-env <env> --reason "<why>"`. With no `control_plane`, forge asks the cluster who you are, mints a ten-minute token for your `dbquery-<member>` ServiceAccount and calls the component through the API server (`scope.transport` is `"query-component"`). `--member` picks one when you are several; `--addr` and `--allow-writable-role` are refused. Exit codes and `--json` are a hosted env's.
- **Known limit:** whoever can create a Deployment in that namespace can mount any Secret in it. Give agents no workload writes there.
- The API server does not verify the component's certificate on the proxy path; the short-lived token is the gate.
