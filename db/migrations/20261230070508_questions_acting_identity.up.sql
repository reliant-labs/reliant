-- forge:backward-compatible — two nullable columns with no default (a catalog-only change) that the previous release never reads or writes; its inserts name their columns.

-- Migration: questions_acting_identity
--
-- An automation can write to GitHub as the Reliant bot. The run that acts on
-- the answer to an ask_question node (on_answer: continue) is a new one, often
-- days later, when the run that asked can no longer be read from Temporal. So
-- the question keeps who that run acted as, as a wait does (waits), and an
-- unattended run that continues for the answer acts the same
-- (internal/handlers/chat/chat_answer_identity.go).
--
-- Rollback: none needed. The previous release never names these columns.
ALTER TABLE questions
    ADD COLUMN acting_identity text,
    ADD COLUMN automation text;

COMMENT ON COLUMN questions.acting_identity IS
    'Who the run that asked an async ask_question node''s question acted as: ''app'' for the Reliant bot, empty for its owner. NULL when it was not recorded, and on every other question.';
COMMENT ON COLUMN questions.automation IS
    'The automation that run belonged to, for the footer on what the bot writes. NULL when acting_identity is, or when it named none.';
