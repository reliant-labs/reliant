//go:build !integration

package obstest

// integrationLane is true in a binary built with -tags=integration, the lane
// that runs the ClickHouse tests. This build has no tag; see
// lane_integration.go.
const integrationLane = false
