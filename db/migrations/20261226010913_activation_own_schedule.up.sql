-- forge:backward-compatible — adds a nullable column only this release reads and writes. The previous release names the columns it selects, updates and re-projects, so it ignores this one, leaves it as it is, and runs such an activation on its declared schedule (in triggers.config).
--
-- An activation of a declared schedule trigger may have its own cron,
-- interval and time zone over the declared ones: {"cron": [...],
-- "interval": "...", "timezone": "..."}. NULL is none. It is kept apart from
-- config, which is rewritten from the declaration.
ALTER TABLE triggers ADD COLUMN own_schedule jsonb;
