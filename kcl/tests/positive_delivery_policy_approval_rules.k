"""
Positive test — the approvals rules beyond a head count: roles may stand in
for named approvers (required = 2 by roles alone), the four-eyes rule, an
expiry and the rollback exemption render on an env with a control plane. An
approvals control that declares none of them renders none of their keys, so
it renders (and hashes) as it did before them.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        approvals = forge.Approvals {mode = "enforce", required = 2, approver_roles = ["owner", "admin"], requester_counts = False, expires = "72h", exempt_rollback = True}
        freeze = forge.Freeze {override = "approval", windows = [
            forge.FreezeWindow {name = "weekend", weekly_start = "Fri 15:00", weekly_end = "Mon 09:00", reason = "no weekend deploys"}
        ]}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_plain = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        approvals = forge.Approvals {mode = "enforce", required = 2, approvers = ["bo@acme.test", "ana@acme.test"], expires = "24h"}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

# The rules on an env with no control plane, in audit, are only recorded.
_self_hosted_audit = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        approvals = forge.Approvals {mode = "audit", requester_counts = False, approver_roles = ["admin"]}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_a = output.delivery_policy.approvals
assert_roles_sorted = _a.approver_roles == ["admin", "owner"]
assert_roles_stand_in = _a.required == 2 and _a.approvers == []
assert_four_eyes = _a.requester_counts == False
assert_expires = _a.expires == "72h"
assert_exempt_rollback = _a.exempt_rollback == True
assert_freeze_override_by_approval = output.delivery_policy.freeze.override == "approval"
assert_plain_has_no_new_keys = len([k for k in ["approver_roles", "requester_counts", "expires", "exempt_rollback"] if k in _plain.delivery_policy.approvals]) == 0
assert_self_hosted_audit = _self_hosted_audit.delivery_policy.approvals.requester_counts == False
