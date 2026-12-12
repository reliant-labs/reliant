"""
Positive test — an env that declares sleep records it in the render, the idle
window in seconds, for `forge env deploy` to converge on the control plane. An
explicit `enabled = False` is recorded too (it turns the setting off), and an
env that declares nothing carries no sleep key, so the setting is left alone.
"""

import forge
import forge.workloads as fw

_api = fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    sleep = forge.Sleep {}
    workloads = [_api]
})

_hour = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    sleep = forge.Sleep {idle = "2h"}
    workloads = [_api]
})

_off = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    sleep = forge.Sleep {enabled = False}
    workloads = [_api]
})

_plain = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    workloads = [_api]
})

assert_default_is_fifteen_minutes = output.sleep.enabled == True and output.sleep.idle_seconds == 900
assert_hours = _hour.sleep.enabled == True and _hour.sleep.idle_seconds == 7200
assert_off_is_recorded = _off.sleep.enabled == False
assert_absent_when_undeclared = "sleep" not in _plain
