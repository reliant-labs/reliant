// Package mlremediator is the in-cluster ML remediation executor
// (cmd/forge-ml-remediator; docs/proposals/ml-remediation.md §2, §3 and §4).
//
// It runs as a leader-elected Deployment in the customer's cluster. It
// watches Nodes and Pods (and JobSets, TrainJobs and Kueue Workloads where
// their CRDs are installed), plans with pkg/mlremediate on every change and
// every pull, and reports what it planned to the control plane over an
// outbound-only Connect connection (PullMlRemediationWork and
// ReportMlRemediation). It never accepts a connection.
//
// In recommend it writes nothing to the cluster but Kubernetes Events (its
// local record, R6) and its leader-election Lease.
//
// The wire contract with the control plane is hand-written proto3 JSON
// (cp.go), as forge's other control-plane clients are: forge links no
// control-plane generated code.
package mlremediator
