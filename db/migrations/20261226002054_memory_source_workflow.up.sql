-- forge:backward-compatible — widens a CHECK: 'brief', which the previous release still writes, stays allowed beside the new 'workflow'.

-- Migration: memory_source_workflow
--
-- A fact a workflow's own step writes for the run's owner has the source
-- 'workflow'. It was 'brief', one built-in's name, though any workflow can
-- write one (reliant/memory.apply_consolidation). Rows the previous release
-- wrote, and writes until it is gone, keep reading: nothing branches on it.
ALTER TABLE memory_sources DROP CONSTRAINT memory_sources_source_kind_check;
ALTER TABLE memory_sources ADD CONSTRAINT memory_sources_source_kind_check CHECK (source_kind IN
    ('chat', 'tool', 'brief', 'workflow', 'voice', 'consolidation', 'import_file', 'user_ui', 'api', 'review')) NOT VALID;
-- Historical 'brief' rows remain valid. Validation runs in a separate
-- transaction, without holding this transaction's ACCESS EXCLUSIVE lock.
