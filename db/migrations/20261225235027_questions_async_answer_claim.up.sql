-- forge:backward-compatible — four nullable columns with no default (a catalog-only change) that the previous release never reads or writes; every existing row is unclaimed, which is NULL.

-- Migration: questions_async_answer_claim
--
-- The claim an answer to an async question holds while it is delivered
-- (internal/handlers/question/async_answer.go). An async question's answer is
-- a message to the thread that asked, and a message cannot be taken back, so
-- of two people answering one question exactly one answer may be delivered:
-- the one the question records. The answer that claims the question first is
-- that one. The claim is set by a conditional update on a pending, unclaimed
-- question, and cleared when the question is resolved with the claimed answer
-- or when the delivery fails with nothing delivered. A claim that outlives its
-- request (a crash, a lost connection) is settled by the next answer: the
-- same person's same answer delivers it again, anyone else's resolves the
-- question with the claimed answer if it was delivered, else clears it.
--
-- answer_claim_response is a copy of the claimed answer, readable as
-- response_data is, and NULL again once the question is resolved or the claim
-- released, so it never outlives the claim. answer_claim_token names one
-- claim, so a request whose claim was settled by someone else never acts on
-- the claim that replaced it: every message and mailbox row written for the
-- answer is written only while the question is still pending under that
-- token, checked in the writing transaction with the row locked FOR SHARE.
ALTER TABLE questions
    ADD COLUMN answer_claimed_by text,
    ADD COLUMN answer_claim_response text,
    ADD COLUMN answer_claimed_at timestamptz,
    ADD COLUMN answer_claim_token text;

COMMENT ON COLUMN questions.answer_claimed_by IS
    'The user whose answer to this async question is being delivered (the chat''s owner included); NULL when no answer holds a claim.';
COMMENT ON COLUMN questions.answer_claim_response IS
    'The claimed answer (response_data''s shape), kept only while the claim is held; NULL otherwise.';
COMMENT ON COLUMN questions.answer_claimed_at IS
    'When the claim was taken; informational only, nothing decides by its age: a claim is settled under the question''s row lock, and the messages written under it are fenced by answer_claim_token.';
COMMENT ON COLUMN questions.answer_claim_token IS
    'forge:readable — a random name for one answer claim, so only the request that holds it resolves or releases it; it grants nothing and opens nothing outside this row, NULL when unclaimed.';
