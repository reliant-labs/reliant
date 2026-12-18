// Package adspec is the per-platform table of the Cogny ad tools GTM ads
// call: which arguments a campaign create may carry, how each platform
// spells its account, status and budget, the follow-up calls (status,
// Reddit's budget, read-back, results), and how their results are read.
//
// It makes no calls and imports only the standard library. Money is
// decided here, so every rule fails closed: an argument it cannot check
// is refused, and a result it cannot read is an error, never a zero.
//
//forge:exclude-contract: pure functions over a per-platform data table; it makes no calls
package adspec
