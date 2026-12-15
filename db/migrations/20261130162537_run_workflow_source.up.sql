-- forge:backward-compatible — adds one nullable column to workflows; the previous release never reads it, and its inserts and targeted updates leave it NULL.

-- Where a run's definitions come from (#1829 stage 1c): the db.RunWorkflowSource
-- JSON its root load describes when it resolves the root and pins the catalog
-- every later load of the run reads (workflow_catalog_snapshots), recorded
-- with the run's "started" status. A successor that carries the pin records
-- the same; one that pins anew (a late wake) records its own.
-- It names the source kind (one machine's synced files, the union of every
-- machine's, or no project), the catalog pin, the machine and the git state
-- its files were synced from, and the root definition the run's ref resolved
-- to (builtin, project or account; its path and content hash). It is a copy,
-- not a reference, so "what did this run execute?" stays answerable after the
-- pinned snapshot is pruned. NULL for a run that started before this column,
-- or whose root load could not record it (the record never fails a run).
ALTER TABLE workflows ADD COLUMN workflow_source_json text;
