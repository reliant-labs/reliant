"""
NEGATIVE: `configRead.scope` is "Namespace" or "Named"; anything else is
refused at authoring time.
"""

# expect: configRead.scope must be "Namespace" or "Named"

import forge.workloads as fw

_w = fw.Workload {
    name = "api"
    configRead = fw.ConfigRead {scope = "All"}
}
