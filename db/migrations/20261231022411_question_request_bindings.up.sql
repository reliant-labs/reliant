-- forge:backward-compatible — Adds request associations without changing existing question rows or readers
-- Migration: question_request_bindings
-- Created: 2026-12-31T02:24:11Z
--
-- The schema is the 466 migration(s) in this directory, applied in order (newest: 20261230092302_chats_end_user_no_fk.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
-- A request can adopt an older pending question. Keep its identity after that
-- question is answered, without duplicating the question or changing its ID.
CREATE TABLE question_request_bindings (
    request_id TEXT PRIMARY KEY,
    question_id TEXT NOT NULL REFERENCES questions(id) ON DELETE CASCADE
);
CREATE INDEX question_request_bindings_question_id_idx ON question_request_bindings(question_id);
COMMENT ON COLUMN question_request_bindings.request_id IS 'forge:public — deterministic workflow request identity';
COMMENT ON COLUMN question_request_bindings.question_id IS 'forge:public — associated question identity';

