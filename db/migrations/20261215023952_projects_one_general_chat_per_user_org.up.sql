-- forge:backward-compatible — previous releases leave system_general_chat false, so their writes cannot violate this partial unique index.
-- CONCURRENTLY must be the only statement in this migration. If a failed
-- build leaves an invalid index, DROP INDEX CONCURRENTLY it before retrying.
CREATE UNIQUE INDEX CONCURRENTLY projects_one_general_chat_per_user_org
    ON projects (user_id, COALESCE(org_id, '')) WHERE system_general_chat;
