-- forge:backward-compatible — additive deletion bookkeeping; existing workflow rows and APIs are unchanged.

-- A deletion intent fences resets before checking Temporal. Verified closure
-- survives a request timeout, so retries need not recheck all closed history.
CREATE TABLE workflow_delete_closures (
    workflow_id text PRIMARY KEY REFERENCES workflows(id) ON DELETE CASCADE,
    verified boolean NOT NULL DEFAULT false
);
