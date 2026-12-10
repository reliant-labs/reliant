// Package mlremediate is the ML remediation planner: given a cluster's nodes
// and pods, the control plane's findings and a declared remediation policy,
// it says which actions a remediation would take now, and which it would hold
// back and why (docs/proposals/ml-remediation.md, §2.4, §2.5 and §4).
//
// # One planner, every host
//
// The same function plans in `forge ml remediation plan` (the read-only dry
// run on a developer's own kube context), in the control plane (proposals
// raised from findings) and, in a later slice, in the in-cluster executor.
// Because all three call [Plan], the same situation yields the same actions
// with the same ids everywhere: a proposal the control plane wrote and one
// the executor reported are one action row. That is why the package is
// public and held to v1.
//
// # What is here
//
//   - [Policy], the forge.dev/ml-remediation/v1 document rendered by KCL
//     (`output.ml_remediation`), with [DefaultPolicy], [Policy.Validate] and
//     [Policy.Digest].
//   - [Input] (with [Node], [Pod], [Finding] and [Recent]) and [Plan], which
//     returns a [Result] of [Action] values.
//
// # What it does not do
//
// It reads nothing and writes nothing: the caller gathers the input (with
// client-go, from an inventory, from a snapshot) and decides what to do with
// the result. It only ever proposes: a policy whose mode is "act" plans
// exactly as "recommend" does; carrying an action out is the executor's.
//
//forge:exclude-contract: a pure-computation library of value types and functions over the input it is handed, with nothing to substitute
package mlremediate
