-- forge:backward-compatible — five new tables the previous release never names; its run event projection keeps writing run_event_log exactly as before (it just enqueues no webhook fan-out), and nothing it reads changes.

-- Migration: webhook_endpoints
-- Created: 2026-11-30T23:04:28Z
--
-- Reliant Engine's webhooks out (dev-docs/design/reliant-engine.md §3.4,
-- dev-docs/design/webhooks-out.md): an org registers endpoints, and every run
-- event (run_event_log) of the org's runs that an endpoint's filter admits is
-- delivered to it, signed per the Standard Webhooks spec, at least once, with
-- exponential retry for 3 days.
--
--   webhook_endpoints          an org's endpoint: url, event-type filter,
--                              enabled, and the failure streak that disables it.
--   webhook_endpoint_secrets   its signing secrets, sealed by the vault under
--                              the org's key. Two are active during a rotation:
--                              the new one, and the old one until expires_at.
--   webhook_outbox             one row per run event of an org with an enabled
--                              endpoint, inserted by the run event projection
--                              in the SAME statement as the run_event_log row
--                              (store.ProjectRunEvent), so an event can never
--                              be missed: it has an outbox row exactly when it
--                              exists. The relay fans each row out to the
--                              org's endpoints and deletes it.
--   webhook_deliveries         one row per (endpoint, run, seq): the delivery
--                              log, id whd-<endpoint>-<run>-<seq>, which is
--                              also its Temporal workflow id.
--   webhook_delivery_attempts  every HTTP attempt of a delivery: status code,
--                              latency, error.
--
-- org_id is control-plane's: an id, no foreign key. All tables are new and
-- empty, so the indexes need no CONCURRENTLY.

CREATE TABLE webhook_endpoints (
    id text NOT NULL,
    org_id text NOT NULL,
    created_by text NOT NULL,
    url text NOT NULL,
    description text NOT NULL DEFAULT '',
    -- The run event types delivered; empty is every type.
    event_types text[] NOT NULL DEFAULT '{}',
    enabled boolean NOT NULL DEFAULT true,
    -- Why the endpoint is disabled: 'user' (an Update) or 'failing' (it failed
    -- every attempt for the disable window). NULL while enabled.
    disabled_reason text,
    disabled_at timestamp with time zone,
    -- The first failed attempt since the last successful one; NULL while the
    -- last attempt succeeded (or none was made).
    failing_since timestamp with time zone,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT webhook_endpoints_pkey PRIMARY KEY (id),
    CONSTRAINT webhook_endpoints_ids_not_blank CHECK (id <> '' AND org_id <> '' AND created_by <> '' AND url <> ''),
    CONSTRAINT webhook_endpoints_disabled_reason_check CHECK (disabled_reason IN ('user', 'failing'))
);
COMMENT ON TABLE webhook_endpoints IS
    'Reliant Engine webhook endpoints: an org''s URL that receives its runs'' events (Standard Webhooks).';

CREATE INDEX idx_webhook_endpoints_org ON webhook_endpoints (org_id, created_at);

CREATE TABLE webhook_endpoint_secrets (
    id text NOT NULL,
    endpoint_id text NOT NULL REFERENCES webhook_endpoints (id) ON DELETE CASCADE,
    org_id text NOT NULL,
    -- vault.Seal(OrgTenant(org_id), secret, "webhook_endpoint_secret:<endpoint>:<id>").
    secret_sealed bytea NOT NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    -- NULL: the current secret. Set by a rotation to the end of its overlap
    -- window; past it the secret signs nothing.
    expires_at timestamp with time zone,
    CONSTRAINT webhook_endpoint_secrets_pkey PRIMARY KEY (id)
);
COMMENT ON TABLE webhook_endpoint_secrets IS
    'Signing secrets of webhook endpoints, sealed by the vault; a rotation keeps the previous one until expires_at.';
COMMENT ON COLUMN webhook_endpoint_secrets.secret_sealed IS 'forge:secret';

CREATE INDEX idx_webhook_endpoint_secrets_endpoint ON webhook_endpoint_secrets (endpoint_id, created_at);

CREATE TABLE webhook_outbox (
    run_id text NOT NULL,
    seq bigint NOT NULL,
    org_id text NOT NULL,
    event_type text NOT NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    -- A relay's lease: another relay may claim the row once it passes.
    claimed_until timestamp with time zone,
    CONSTRAINT webhook_outbox_pkey PRIMARY KEY (run_id, seq)
);
COMMENT ON TABLE webhook_outbox IS
    'Run events awaiting webhook fan-out; written with the run_event_log row, deleted once every matching endpoint''s delivery has started.';

CREATE INDEX idx_webhook_outbox_created ON webhook_outbox (created_at);

CREATE TABLE webhook_deliveries (
    id text NOT NULL,
    endpoint_id text NOT NULL REFERENCES webhook_endpoints (id) ON DELETE CASCADE,
    org_id text NOT NULL,
    run_id text NOT NULL,
    seq bigint NOT NULL,
    event_type text NOT NULL,
    -- pending: started, not yet settled; succeeded: an attempt got a 2xx;
    -- failed: the retry window ran out, or the endpoint was disabled.
    status text NOT NULL DEFAULT 'pending',
    attempts integer NOT NULL DEFAULT 0,
    last_status_code integer,
    last_error text,
    last_latency_ms integer,
    last_attempt_at timestamp with time zone,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    completed_at timestamp with time zone,
    CONSTRAINT webhook_deliveries_pkey PRIMARY KEY (id),
    CONSTRAINT webhook_deliveries_endpoint_event_key UNIQUE (endpoint_id, run_id, seq),
    CONSTRAINT webhook_deliveries_status_check CHECK (status IN ('pending', 'succeeded', 'failed'))
);
COMMENT ON TABLE webhook_deliveries IS
    'Webhook delivery log: one row per (endpoint, run event); its id is the delivery''s Temporal workflow id.';

CREATE INDEX idx_webhook_deliveries_endpoint ON webhook_deliveries (endpoint_id, created_at DESC, id DESC);

CREATE TABLE webhook_delivery_attempts (
    delivery_id text NOT NULL REFERENCES webhook_deliveries (id) ON DELETE CASCADE,
    attempt integer NOT NULL,
    attempted_at timestamp with time zone NOT NULL,
    status_code integer,
    latency_ms integer NOT NULL DEFAULT 0,
    error text,
    succeeded boolean NOT NULL,
    CONSTRAINT webhook_delivery_attempts_pkey PRIMARY KEY (delivery_id, attempt)
);
COMMENT ON TABLE webhook_delivery_attempts IS
    'Every HTTP attempt of a webhook delivery: status code, latency and error.';
