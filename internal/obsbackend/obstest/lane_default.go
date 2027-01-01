//go:build !integration

package obstest

// integrationLane is true in a binary built with -tags=integration, the lane
// that runs the ClickHouse tests. This build has no tag; see
// lane_integration.go.
//
// A variable, not a constant: scripts/ci-golangci-changed.sh lints a package
// once for several tag sets only when the packages it uses are the same code
// under each, and a constant is folded into the code that reads it.
var integrationLane = false
