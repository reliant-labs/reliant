# Frozen: a root load the database did not answer fails the run (recorded before root-load-waits-for-database)

`root_load_outage_failed.json` is a `replay-root-load-outage` run recorded on
`74a558fe67`. The local attempts of its root load fail as a database that did
not answer would, and the run fails there.

After the change the same run records a marker and loads again as a regular
activity, which waits for the database. What keeps this history replaying is
`rootLoadWaitGate` (`internal/workflow/runtime/db_outage.go`), asked only once
a root load has failed for the database: this history has no marker there, so
the run fails as it did. With the gate removed, `TestReplayFixtures` fails
this set.

It was recorded with `TestGenerateFixture_RootLoadOutage`, with no scripted
turn, waiting for the run to fail, and the pre-change runtime. The machine's
name in it was replaced with `fixture`. Retire this set only together with the
gate, once no run started before the gate's deploy can still be open.
