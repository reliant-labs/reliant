-- forge:backward-compatible — nullable column; previous releases can omit it.
SET LOCAL lock_timeout = '5s';

-- Retain the originating identity even after end-user deletion. Empty means
-- the run had no end user; NULL means an older job whose identity is unknown.
-- Deliberately no FK: deletion must not reclassify a pending render.
ALTER TABLE public.video_generation_jobs ADD COLUMN end_user_id text;
