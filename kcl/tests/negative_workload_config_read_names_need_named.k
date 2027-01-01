"""
NEGATIVE: `configRead` names objects only under scope "Named". Scope
"Namespace" already reads every ConfigMap and Secret, so names beside it would
look like a narrowing that is not there.
"""

# expect: configRead.secrets and configRead.configMaps need scope = "Named"

import forge.workloads as fw

_w = fw.Workload {
    name = "api"
    configRead = fw.ConfigRead {scope = "Namespace", secrets = ["api-tls"]}
}
