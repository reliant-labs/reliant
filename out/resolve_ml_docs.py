"""Resolve the ML proposal tables, retaining each side's independent updates."""
from pathlib import Path
import re

root = Path(__file__).resolve().parents[1]
pattern = re.compile(r'^<<<<<<<[^\n]*\n(.*?)^=======\n(.*?)^>>>>>>>[^\n]*\n', re.M | re.S)

p = root / 'docs/proposals/ml-mvp.md'
s = p.read_text()
assert len(list(pattern.finditer(s))) == 1

def mvp(match):
    result = match[2]
    old = "forge's node agent on the cluster and an observability destination"
    new = "forge's node agent on the cluster (one with no forge workload gets it from a `forge.NodeAgent` in `Observability.node_agents`, which can also override the inventory per cluster) and an observability destination"
    assert result.count(old) == 1
    return result.replace(old, new)

p.write_text(pattern.sub(mvp, s))
p = root / 'docs/proposals/ml-workloads.md'
s = p.read_text()
# Restore the opening marker removed while inspecting the first prose conflict.
s = s.replace("2. **Continuous: the cluster collector's Kubernetes inventory.**\n", "<<<<<<< HEAD\n2. **Continuous: the cluster collector's Kubernetes inventory.**\n", 1)
assert len(list(pattern.finditer(s))) == 7
number = 0

def workloads(match):
    global number
    number += 1
    ours, theirs = match[1], match[2]
    if number in (1, 2, 5, 6):
        # The PR separates telemetry/inventory from MLStack and documents the
        # actual inventory receiver; other rows are unchanged apart from padding.
        return ours
    if number == 3:
        # Main adds the OTel attribute inventory after the shared table.
        extra = theirs[theirs.index('\n### Attribute names'):]
        return ours + extra
    if number == 4:
        # Keep the PR's explicit Telemetry fixes, plus main's precise step metric.
        return ours.replace('no `ml.train.*` series', 'no `ml.train.step` series').replace('neither `ml.train.*` series', 'neither `ml.train.step` series')
    assert number == 7
    return ("   - The cluster collector's generic, opt-in Kubernetes inventory and events\n"
            "     (`ObservabilityAgent.kubernetes_inventory`, `k8sobjects`; forge#2998) in\n"
            "     `pkg/deploy/observability.go`: an observability capability any app can\n"
            "     opt into, not part of MLStack. It replaces the earlier `MLCollector` type.\n")

p.write_text(pattern.sub(workloads, s))
