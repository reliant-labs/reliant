// Copyright (c) 2026 Reliant Labs

package waits

import reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"

// Describe says a stored condition in a few words ("PR o/r#12 merged"),
// the way a generated title names it: for the wait tools' results and
// lists.
func Describe(c *reliantv1.WaitCondition) string { return describe(c) }
