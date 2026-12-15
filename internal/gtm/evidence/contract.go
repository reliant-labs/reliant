// Copyright (c) 2026 Reliant Labs

// Package evidence is gtm.EvidenceChecker over public https: the server's own check
// of the evidence an agent verifies a GTM fact on.
//
// forge:outbound-io
//
// It is the outbound adapter to the public web. CheckQuote reads a fact's
// source URL and looks for the agent's excerpt in it:
//
//   - A repo permalink pinned to a full commit SHA (github.com …/blob/<sha>/,
//     gitlab.com …/-/blob/<sha>/, bitbucket.org …/src/<sha>/) is read as that
//     file's raw text at that commit, and the excerpt must be within the line
//     range the link names (the whole file without one):
//     gtm.VerifiedCodePermalink. The commit pins it: the file can never say
//     something else later.
//   - Any other https URL is read as a page (HTML reduced to its text, or a
//     text, JSON or XML body as it is), and the excerpt must be in it:
//     gtm.VerifiedQuoteFound, as of the check.
//
// Matching is verbatim but for spacing: whitespace is ignored on both sides,
// HTML entities are decoded, typographic quotes and dashes read as their
// ASCII forms, and markdown emphasis an agent's fetch tool may add (*, _, `)
// is ignored. Case counts.
//
// Every read is a GET of public https only: no credentials, no cookies, at
// most MaxRedirects https redirects, MaxBodyBytes and FetchTimeout, and
// through the deployment's egress guard (netguard.ForDeployment), which
// refuses private, loopback, link-local and metadata addresses at the
// socket, after DNS and on every redirect. A refusal is a *gtm.EvidenceError
// in fixed words: never the page's text, a header or a transport error.
//
// Its contract is the consumer's, gtm.EvidenceChecker: Service embeds it and adds
// nothing, so the two cannot drift. internal/app builds it (New) with the
// process's network config.
//
//forge:provided
package evidence

import "github.com/reliant-labs/reliant/internal/gtm"

// Service is the consumer's contract, gtm.EvidenceChecker.
type Service interface {
	gtm.EvidenceChecker
}
