-- forge:backward-compatible — validates the three purpose CHECKs the previous migration widened; VALIDATE takes a lock that blocks neither reads nor writes.

-- Migration: llm_usage_purpose_voice_validate

ALTER TABLE llm_call_usage VALIDATE CONSTRAINT llm_call_usage_purpose_check;
ALTER TABLE llm_call_usage_daily VALIDATE CONSTRAINT llm_call_usage_daily_purpose_check;
ALTER TABLE llm_org_usage_daily VALIDATE CONSTRAINT llm_org_usage_daily_purpose_check;
