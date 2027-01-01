---
name: deploy/rbac
description: A workload's Kubernetes identity — the ServiceAccount, Role and ClusterRole forge renders from namespacedRBAC, clusterRBAC and an operator's CRDs, the default config read every Role carries, and configRead, which narrows that read to named Secrets and ConfigMaps (or none) for least privilege.
---

# A workload's Kubernetes identity

Every scheduled workload gets ONE ServiceAccount, named after it. Whether it
also gets API permissions, and a mounted token, depends on what it declares:

| The workload | Renders |
|---|---|
| no RBAC (a plain service, worker, job, cron) | the ServiceAccount, `automountServiceAccountToken: false`, no Role |
| `namespacedRBAC`, `clusterRBAC`, or `kind = "operator"` | the ServiceAccount, a namespaced `Role` + `RoleBinding`, and a `ClusterRole` + `ClusterRoleBinding` when it has cluster-scoped intent (`clusterRBAC`, an operator's CRDs); the token is mounted |
| `serviceAccount = "<existing>"` | nothing: the identity is owned elsewhere, so RBAC fields are refused |

The namespaced Role holds, in order:

1. **The config read**: by default `get`, `list` and `watch` on every
   ConfigMap and Secret in the workload's namespace.
2. An operator's `coordination.k8s.io` leases, when it elects a leader.
3. Your `namespacedRBAC`.

The ClusterRole never carries the config read.

## Least privilege: `configRead`

The default config read lets the workload read every Secret in its
namespace, including ones it never uses. When a workload reads a few known
objects through the API, or none (it gets its config from env and mounted
volumes, which need no RBAC), say so:

```kcl
fw.Workload {
    name = "reconciler"
    kind = "worker"
    namespacedRBAC = [{apiGroups = ["example.com"], resources = ["widgets"], verbs = ["list", "watch"]}]
    # Reads exactly these through the API, and no other Secret or ConfigMap.
    configRead = forge.ConfigRead {scope = "Named", secrets = ["reconciler-tls"], configMaps = ["reconciler-settings"]}
}

fw.Workload {
    name = "manager"
    kind = "operator"
    crds = ["Widget"]
    configRead = forge.ConfigRead {scope = "Named"}   # reads no Secret or ConfigMap
}
```

| `configRead` | The Role's config read |
|---|---|
| unset, or `{scope = "Namespace"}` | `get`/`list`/`watch` on all ConfigMaps and Secrets (unchanged default) |
| `{scope = "Named", secrets = [...], configMaps = [...]}` | the same verbs, one rule per resource, with `resourceNames` = exactly those names |
| `{scope = "Named"}` | none |

What it does not change: `namespacedRBAC`, `clusterRBAC`, an operator's lease
and CRD rules. A Role left with no rule at all is not rendered. Naming an
object is a grant in itself: a workload with no other RBAC that names one gets
its Role, binding and token.

**What a named rule authorizes.** Kubernetes authorizes `get` of a named
object directly. A `list` or `watch` is allowed only when it selects that one
object with a `metadata.name` field selector. So:

- a client that `get`s by name works;
- a controller-runtime or client-go informer over the whole namespace is
  refused; scope its cache to the object (`cache.ByObject` with a field
  selector) or read it with an uncached client;
- a Secret mounted as a volume or referenced from `env` (`forge.SecretRef`)
  is read by the kubelet, not by the workload's token, and needs no entry here.

**Finding what a workload reads.** Search its code for API reads of
`Secret`/`ConfigMap` (`client.Get`, `CoreV1().Secrets(...)`, informers and
cache `ByObject` entries, a config-reload watch), not its env or volumes. A
missing name fails as `secrets "x" is forbidden` at the first read; add that
one name. Never go back to the namespace-wide read to fix it.

Refused where there is nothing to scope: kind `tool`, a gating job (`before`),
beside `serviceAccount`, on a host or compose runtime, and on Reliant Cloud
(hosted workloads have no Kubernetes API access).
