"""
Positive test — admin actions per env: an enabled declaration renders the
policy (roles, approvals, limits, key generation, port) and the per-action
overrides, lists sorted and only the overrides' set fields present. An env that
leaves admin actions unset, or declares them with enabled = False, renders no
admin_actions key at all: absence is the off switch, so it renders (and
hashes) as it did before them.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}
_api = fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {
        enabled = True
        roles = {
            support = forge.AdminRole {members = ["bo@acme.test", "ana@acme.test"]}
            billing = forge.AdminRole {org_roles = ["admin", "owner"]}
        }
        approvals = forge.Approvals {mode = "enforce", required = 2, approvers = ["ana@acme.test", "bo@acme.test"], requester_counts = False, expires = "2h"}
        impersonation = True
        rate_per_minute = 10
        bulk_max_rows = 50
        key_generation = 2
        actions = {
            "OrderService.RefundOrder" = forge.AdminActionPolicy {roles = ["billing"], bulk_max_rows = 10}
            "acme.users.v1.UserService/DeleteUser" = forge.AdminActionPolicy {enabled = False}
            "OrderService.ResendReceipt" = forge.AdminActionPolicy {approvals = forge.Approvals {mode = "enforce"}}
        }
    }
    workloads = [_api]
})

_defaults = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = True}
    workloads = [_api]
})

_disabled = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {roles = {support = forge.AdminRole {members = ["ana@acme.test"]}}}
    workloads = [_api]
})

_unset = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    workloads = [_api]
})

# Disabled on an env with no control plane is not refused: it offers nothing.
_self_hosted_disabled = forge.render(forge.Bundle {
    project = "demo"
    admin_actions = forge.AdminActions {enabled = False}
    workloads = [_api]
})

_a = output.admin_actions
assert_enabled = _a.enabled == True
assert_port = _a.port == 9444
assert_members_sorted = _a.roles.support.members == ["ana@acme.test", "bo@acme.test"]
assert_org_roles_sorted = _a.roles.billing.org_roles == ["admin", "owner"] and _a.roles.billing.members == []
assert_approvals = _a.approvals.mode == "enforce" and _a.approvals.required == 2 and _a.approvals.requester_counts == False and _a.approvals.expires == "2h"
assert_limits = _a.impersonation == True and _a.rate_per_minute == 10 and _a.bulk_max_rows == 50 and _a.key_generation == 2
assert_override_roles = _a.actions["OrderService.RefundOrder"].roles == ["billing"] and _a.actions["OrderService.RefundOrder"].bulk_max_rows == 10 and _a.actions["OrderService.RefundOrder"].enabled == True
assert_override_hidden = _a.actions["acme.users.v1.UserService/DeleteUser"].enabled == False and "roles" not in _a.actions["acme.users.v1.UserService/DeleteUser"]
assert_override_approvals = _a.actions["OrderService.ResendReceipt"].approvals.mode == "enforce" and "bulk_max_rows" not in _a.actions["OrderService.ResendReceipt"]
assert_defaults = _defaults.admin_actions == {"enabled": True, "port": 9444, "roles": {}, "impersonation": False, "rate_per_minute": 30, "bulk_max_rows": 100, "key_generation": 1, "actions": {}}
assert_disabled_renders_nothing = "admin_actions" not in _disabled
assert_unset_renders_nothing = "admin_actions" not in _unset
assert_self_hosted_disabled_renders_nothing = "admin_actions" not in _self_hosted_disabled
