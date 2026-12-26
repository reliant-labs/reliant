-- forge:backward-compatible — three nullable columns with no default (a catalog-only change) that the previous release never reads or writes; every existing row owes nothing, which is NULL.

-- Migration: questions_answer_delivery
--
-- An ask_question node's question with on_answer: continue records its answer
-- before anything can start or wake a run that reads it, so the message that
-- carries the answer is owed until the chat accepts it
-- (internal/handlers/question/node_answer.go). The marker is on the question's
-- own row so that one statement stores the answer and the debt: there is no
-- state where an accepted answer is stored and nothing remembers to send it.
-- The request that stored it sends it at once; the reconciler sends what a
-- failed or crashed request left.
ALTER TABLE questions
    ADD COLUMN answer_delivery_due_at timestamptz,
    ADD COLUMN answer_delivery_by_person boolean,
    ADD COLUMN answer_delivery_after_run text;

COMMENT ON COLUMN questions.answer_delivery_due_at IS
    'Set while this question''s recorded answer is still to be sent to its chat: the earliest time the reconciler may try. NULL when nothing is owed.';
COMMENT ON COLUMN questions.answer_delivery_by_person IS
    'Whether the owed answer was given by a person signed in to the app, so that sending it later has the standing it would have had then. NULL when nothing is owed.';
COMMENT ON COLUMN questions.answer_delivery_after_run IS
    'The chat''s run when the owed answer''s message was last offered to one (woken or started), empty when there was none: a different run found later started with the message there, so no other is started. NULL until offered, and when nothing is owed.';
