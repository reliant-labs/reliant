// Package runbook is the runbook page format: a page's frontmatter and body,
// the rules that make one valid, the repo store's layout (docs/runbooks/), and
// the one binding query every consumer runs (Resolve). It is the contract the
// forge CLI and the control plane share, so it imports only the standard
// library and a YAML decoder.
//
// A page is markdown with YAML frontmatter, the shape of a SKILL.md:
//
//	---
//	name: alerts/error-rate
//	description: ServiceErrorRateHigh — over 5% of a service's requests failed.
//	kind: alert
//	binds:
//	  alerts: [error-rate]
//	links: [services/orders]
//	---
//
//	# ServiceErrorRateHigh
//	…see [[dependencies/postgres]]…
//
// The name is the page's identity, unique in a project across every store. A
// page's trust state, author and sources are never frontmatter: a repo page is
// reviewed by the PR that merged it, a hosted page by a member, recorded beside
// its revision. Parse refuses those keys, so no one can mark their own text
// reviewed by typing a line.
//
// The design is forge's docs/proposals/runbooks.md.
package runbook
