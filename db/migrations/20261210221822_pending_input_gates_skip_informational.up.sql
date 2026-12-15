-- forge:backward-compatible — replaces a view with the same columns in the same order (so chats_with_activity, which reads it, stays valid); the previous release never writes the rows it now skips, and reads the view by the same column names.

-- An access request for a connection (an approval whose entity id starts
-- connection_grant_request:) is an informational card: the run that asked has
-- already failed, an administrator decides it whenever they get to it, and it
-- blocks nothing. It is not a gate, so it must not make its chat read
-- AWAITING_INPUT.
--
-- The same view as 20261022020559_async_questions, with those cards left out.
CREATE OR REPLACE VIEW pending_input_gates AS
SELECT
    g.kind,
    g.id,
    g.chat_id,
    g.thread_id,
    g.run_id,
    r.state AS run_state,
    r.stop_reason AS run_stop_reason,
    (r.id IS NULL OR NOT (r.state = 3 AND r.stop_reason IN (1, 2, 4))) AS live,
    g.created_at
FROM (
    SELECT
        'approval'::text AS kind,
        a.id,
        a.chat_id,
        a.thread_id,
        a.created_at,
        (
            SELECT w.id FROM workflows w
            WHERE w.chat_id = a.chat_id AND w.thread = a.thread_id
            ORDER BY w.created_at DESC, w.id DESC
            LIMIT 1
        ) AS run_id
    FROM approvals a
    WHERE a.status = 1
      AND NOT starts_with(a.entity_id, 'connection_grant_request:')

    UNION ALL

    SELECT
        'question'::text,
        q.id,
        q.chat_id,
        NULLIF(q.thread_id, ''),
        q.created_at,
        COALESCE(
            (SELECT w.id FROM workflows w WHERE w.id = q.workflow_id AND w.chat_id = q.chat_id),
            (
                SELECT w.id FROM workflows w
                WHERE w.chat_id = q.chat_id AND w.thread = q.thread_id
                ORDER BY w.created_at DESC, w.id DESC
                LIMIT 1
            )
        )
    FROM questions q
    WHERE q.status = 1
      AND NOT q.async
) g
LEFT JOIN workflows r ON r.id = g.run_id;
