package project_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// An app scheduled for deletion blocks the move until it is purged, so the
// refusal says when that is, and that it may be given away instead.
func TestMoveProjectToOrg_SaysWhenADeletedAppWillBeGone(t *testing.T) {
	f := newAppsMove(t)
	f.apps = []string{"shop"}
	f.purging = map[string]time.Time{"shop": time.Date(2027, 1, 8, 12, 0, 0, 0, time.UTC)}
	f.link("shop", "app-1")
	err := f.move()
	f.requireOwnsApp(err, "the app shop")
	assert.Contains(t, err.Error(),
		"shop is scheduled for deletion and blocks the move until it is purged, on or after 2027-01-08 12:00 UTC, unless you give it to another project")
	assert.NotContains(t, err.Error(), "delete it")
}

func TestMoveProjectToOrg_SaysADeletedAppStillBlocksForAWeek(t *testing.T) {
	f := newAppsMove(t)
	f.apps = []string{"shop"}
	f.link("shop", "app-1")
	err := f.move()
	f.requireOwnsApp(err, "the app shop")
	assert.Contains(t, err.Error(), "give shop to another project, or delete it and wait until it is purged, 7 days later")
}
