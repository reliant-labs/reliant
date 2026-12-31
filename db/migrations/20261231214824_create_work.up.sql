-- forge:backward-compatible — new tables only; nothing existing is read or changed, and the previous release never names them.

-- Migration: create_work
-- Created: 2026-12-31T16:15:22Z
--
-- Tasks and goals, the `work` feature (dev-docs/design/work.md;
-- reliant.v1.WorkService; internal/work): an org's lanes, goals, tags and
-- tasks, what a task waits on, which run is working on it (claims), links,
-- comments, history and task numbers. Nothing reads or writes these tables
-- until WorkService is served, and then only for orgs staff granted the
-- `work` entitlement. A chat's plan (plans, tasks) is unrelated and untouched.
--
-- Tenancy: every row carries org_id. Orgs live in control-plane, so org_id has
-- no foreign key. A link between rows of this feature is a composite foreign
-- key on (org_id, <link>), so a row can only link a row of its own org.
-- work_task_projects.project_id is the exception: a project's org can change
-- (org-project move), so it references projects (id) alone, and the service
-- checks the org on write and on read.
--
-- People and runs are named by id with no foreign key (there is no users
-- table, and a chat or run can be deleted). What a person wrote is the org's,
-- as with gtm_*: it stays, under their opaque id, when their account goes.
--
-- Closed sets mirror internal/work's Go sets (forge:closed-set), so forge lint
-- names a value one side has and the other lacks.
--
-- The tables are new and empty, so their indexes are built here, in the
-- transaction that creates them.
--
-- Post-deploy verification (prod): the tables exist and are empty:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify work tables" \
--     "SELECT (SELECT count(*) FROM work_tasks), (SELECT count(*) FROM work_lanes)"
--
-- Rollback: none needed. The previous release never names these tables.

-- A board column. The name is the org's own; the category is what code and
-- workflows rely on. Seeded on the org's first use.
CREATE TABLE work_lanes (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    name TEXT NOT NULL CHECK (btrim(name) <> '' AND length(name) <= 80),
    category TEXT NOT NULL,
    position INTEGER NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT work_lanes_category_known CHECK (category IN ('triage', 'ready', 'in_progress', 'review', 'shipping', 'done', 'dropped')),
    CONSTRAINT work_lanes_org_id_id_key UNIQUE (org_id, id)
);
COMMENT ON CONSTRAINT work_lanes_category_known ON work_lanes IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllCategories';
CREATE UNIQUE INDEX work_lanes_org_id_name_key ON work_lanes (org_id, lower(name));
CREATE INDEX work_lanes_org_id_position_idx ON work_lanes (org_id, position);

-- An outcome that takes several tasks. Goals nest, at most 5 deep (the
-- service checks depth and cycles).
CREATE TABLE work_goals (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    title TEXT NOT NULL CHECK (btrim(title) <> ''),
    description TEXT NOT NULL DEFAULT '',
    done_when TEXT NOT NULL DEFAULT '',
    owner_user_id TEXT CHECK (owner_user_id <> ''),
    due_on DATE,
    parent_goal_id TEXT,
    -- Set by a person; a goal never closes itself.
    closed_at TIMESTAMPTZ,
    version INTEGER NOT NULL DEFAULT 1 CHECK (version > 0),
    created_by_kind TEXT NOT NULL,
    created_by_user_id TEXT NOT NULL,
    created_by_run_id TEXT NOT NULL DEFAULT '',
    created_by_workflow TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT work_goals_created_by_kind_known CHECK (created_by_kind IN ('person', 'agent')),
    CONSTRAINT work_goals_not_own_parent CHECK (parent_goal_id <> id),
    CONSTRAINT work_goals_org_id_id_key UNIQUE (org_id, id),
    CONSTRAINT work_goals_parent_same_org_fkey FOREIGN KEY (org_id, parent_goal_id)
        REFERENCES work_goals (org_id, id)
);
COMMENT ON CONSTRAINT work_goals_created_by_kind_known ON work_goals IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllAuthorKinds';
CREATE INDEX work_goals_org_id_parent_idx ON work_goals (org_id, parent_goal_id);
CREATE INDEX work_goals_org_id_created_at_idx ON work_goals (org_id, created_at);

-- A label on a task or goal. Tags nest, at most 5 deep.
CREATE TABLE work_tags (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    name TEXT NOT NULL CHECK (btrim(name) <> '' AND length(name) <= 80),
    parent_tag_id TEXT,
    color TEXT NOT NULL DEFAULT '' CHECK (length(color) <= 32),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT work_tags_not_own_parent CHECK (parent_tag_id <> id),
    CONSTRAINT work_tags_org_id_id_key UNIQUE (org_id, id),
    CONSTRAINT work_tags_parent_same_org_fkey FOREIGN KEY (org_id, parent_tag_id)
        REFERENCES work_tags (org_id, id)
);
-- A name is taken once under one parent ('' stands for the root: two NULLs
-- would not collide).
CREATE UNIQUE INDEX work_tags_org_id_parent_name_key ON work_tags (org_id, COALESCE(parent_tag_id, ''), lower(name));
CREATE INDEX work_tags_org_id_parent_idx ON work_tags (org_id, parent_tag_id);

-- One result someone can check. Named `work_*` because `tasks` is a chat's
-- private checklist.
CREATE TABLE work_tasks (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    -- Counts up per org (work_org_counters), never reused; shown as T-<number>.
    number BIGINT NOT NULL CHECK (number > 0),
    title TEXT NOT NULL CHECK (btrim(title) <> ''),
    description TEXT NOT NULL DEFAULT '',
    done_when TEXT NOT NULL DEFAULT '',
    lane_id TEXT NOT NULL,
    -- Orders tasks of equal priority within a lane.
    position DOUBLE PRECISION NOT NULL DEFAULT 0,
    priority TEXT NOT NULL DEFAULT 'none',
    -- The order priorities are worked in; the board, lists and claim-next sort
    -- by (priority_rank, position, number).
    priority_rank SMALLINT NOT NULL GENERATED ALWAYS AS (
        CASE priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END
    ) STORED,
    goal_id TEXT,
    assignee_kind TEXT,
    assignee_id TEXT CHECK (assignee_id <> ''),
    -- Where the task lives. A task from outside keeps its title, description,
    -- priority and status there; claims, runs and links are always ours.
    source TEXT NOT NULL DEFAULT 'reliant',
    source_ref TEXT NOT NULL DEFAULT '',
    source_url TEXT NOT NULL DEFAULT '',
    created_by_kind TEXT NOT NULL,
    created_by_user_id TEXT NOT NULL,
    created_by_run_id TEXT NOT NULL DEFAULT '',
    created_by_workflow TEXT NOT NULL DEFAULT '',
    -- The last fence number handed out; each claim takes the next.
    next_fence BIGINT NOT NULL DEFAULT 0 CHECK (next_fence >= 0),
    -- Optimistic concurrency: an update names the version it read.
    version INTEGER NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT work_tasks_priority_known CHECK (priority IN ('urgent', 'high', 'medium', 'low', 'none')),
    CONSTRAINT work_tasks_assignee_kind_known CHECK (assignee_kind IN ('person', 'agent')),
    CONSTRAINT work_tasks_assignee_whole CHECK ((assignee_kind IS NULL) = (assignee_id IS NULL)),
    CONSTRAINT work_tasks_source_known CHECK (source IN ('reliant', 'github', 'linear')),
    CONSTRAINT work_tasks_created_by_kind_known CHECK (created_by_kind IN ('person', 'agent')),
    CONSTRAINT work_tasks_org_id_id_key UNIQUE (org_id, id),
    CONSTRAINT work_tasks_org_id_number_key UNIQUE (org_id, number),
    CONSTRAINT work_tasks_lane_same_org_fkey FOREIGN KEY (org_id, lane_id)
        REFERENCES work_lanes (org_id, id),
    CONSTRAINT work_tasks_goal_same_org_fkey FOREIGN KEY (org_id, goal_id)
        REFERENCES work_goals (org_id, id)
);
COMMENT ON CONSTRAINT work_tasks_priority_known ON work_tasks IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllPriorities';
COMMENT ON CONSTRAINT work_tasks_assignee_kind_known ON work_tasks IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllAssigneeKinds';
COMMENT ON CONSTRAINT work_tasks_source_known ON work_tasks IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllSources';
COMMENT ON CONSTRAINT work_tasks_created_by_kind_known ON work_tasks IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllAuthorKinds';
-- The board: a lane's tasks in order.
CREATE INDEX work_tasks_board_idx ON work_tasks (org_id, lane_id, priority_rank, position, number);
-- Lists and claim-next across lanes, in the same order.
CREATE INDEX work_tasks_order_idx ON work_tasks (org_id, priority_rank, position, number);
CREATE INDEX work_tasks_goal_idx ON work_tasks (org_id, goal_id) WHERE goal_id IS NOT NULL;
CREATE INDEX work_tasks_assignee_idx ON work_tasks (org_id, assignee_kind, assignee_id) WHERE assignee_id IS NOT NULL;

CREATE TABLE work_task_tags (
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    task_id TEXT NOT NULL,
    tag_id TEXT NOT NULL,
    PRIMARY KEY (org_id, task_id, tag_id),
    CONSTRAINT work_task_tags_task_same_org_fkey FOREIGN KEY (org_id, task_id)
        REFERENCES work_tasks (org_id, id) ON DELETE CASCADE,
    CONSTRAINT work_task_tags_tag_same_org_fkey FOREIGN KEY (org_id, tag_id)
        REFERENCES work_tags (org_id, id) ON DELETE CASCADE
);
CREATE INDEX work_task_tags_tag_idx ON work_task_tags (org_id, tag_id);

CREATE TABLE work_goal_tags (
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    goal_id TEXT NOT NULL,
    tag_id TEXT NOT NULL,
    PRIMARY KEY (org_id, goal_id, tag_id),
    CONSTRAINT work_goal_tags_goal_same_org_fkey FOREIGN KEY (org_id, goal_id)
        REFERENCES work_goals (org_id, id) ON DELETE CASCADE,
    CONSTRAINT work_goal_tags_tag_same_org_fkey FOREIGN KEY (org_id, tag_id)
        REFERENCES work_tags (org_id, id) ON DELETE CASCADE
);
CREATE INDEX work_goal_tags_tag_idx ON work_goal_tags (org_id, tag_id);

CREATE TABLE work_task_projects (
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    task_id TEXT NOT NULL,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    PRIMARY KEY (org_id, task_id, project_id),
    CONSTRAINT work_task_projects_task_same_org_fkey FOREIGN KEY (org_id, task_id)
        REFERENCES work_tasks (org_id, id) ON DELETE CASCADE
);
-- Led by project_id: deleting a project looks its rows up by it alone.
CREATE INDEX work_task_projects_project_idx ON work_task_projects (project_id, org_id);

-- What a task waits on. A task is waiting while any of its rows is uncleared,
-- so it can wait on several things. Waiting is not a lane.
CREATE TABLE work_waits (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    task_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    -- kind task: the task waited on. The wait clears itself when that task
    -- enters a done or dropped lane.
    on_task_id TEXT,
    -- kind person or attempts: who is asked. NULL means any member.
    on_user_id TEXT CHECK (on_user_id <> ''),
    -- kind attempts: the role that failed three times in a row.
    role TEXT CONSTRAINT work_waits_role_slug CHECK (role ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
    note TEXT NOT NULL DEFAULT '' CHECK (length(note) <= 2000),
    created_by_kind TEXT NOT NULL,
    created_by_user_id TEXT NOT NULL DEFAULT '',
    created_by_run_id TEXT NOT NULL DEFAULT '',
    -- The asking run's workflow, kept for display.
    created_by_workflow TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    cleared_at TIMESTAMPTZ,
    cleared_by_kind TEXT,
    cleared_by_user_id TEXT NOT NULL DEFAULT '',
    CONSTRAINT work_waits_kind_known CHECK (kind IN ('task', 'person', 'condition', 'attempts')),
    CONSTRAINT work_waits_created_by_kind_known CHECK (created_by_kind IN ('person', 'agent', 'system')),
    CONSTRAINT work_waits_cleared_by_kind_known CHECK (cleared_by_kind IN ('person', 'agent', 'system')),
    CONSTRAINT work_waits_cleared_whole CHECK ((cleared_at IS NULL) = (cleared_by_kind IS NULL)),
    CONSTRAINT work_waits_task_shape CHECK ((kind = 'task') = (on_task_id IS NOT NULL)),
    CONSTRAINT work_waits_user_shape CHECK (on_user_id IS NULL OR kind IN ('person', 'attempts')),
    CONSTRAINT work_waits_role_shape CHECK ((kind = 'attempts') = (role IS NOT NULL)),
    CONSTRAINT work_waits_condition_said CHECK (kind <> 'condition' OR btrim(note) <> ''),
    CONSTRAINT work_waits_not_on_itself CHECK (on_task_id <> task_id),
    CONSTRAINT work_waits_task_same_org_fkey FOREIGN KEY (org_id, task_id)
        REFERENCES work_tasks (org_id, id) ON DELETE CASCADE,
    CONSTRAINT work_waits_on_task_same_org_fkey FOREIGN KEY (org_id, on_task_id)
        REFERENCES work_tasks (org_id, id) ON DELETE CASCADE
);
COMMENT ON CONSTRAINT work_waits_kind_known ON work_waits IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllWaitKinds';
COMMENT ON CONSTRAINT work_waits_created_by_kind_known ON work_waits IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllActorKinds';
COMMENT ON CONSTRAINT work_waits_cleared_by_kind_known ON work_waits IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllActorKinds';
-- One open wait per thing waited on.
CREATE UNIQUE INDEX work_waits_open_key ON work_waits (
    org_id, task_id, kind,
    COALESCE(on_task_id, ''),
    (CASE WHEN kind = 'person' THEN COALESCE(on_user_id, '') ELSE '' END),
    COALESCE(role, ''),
    (CASE WHEN kind = 'condition' THEN md5(note) ELSE '' END)
) WHERE cleared_at IS NULL;
CREATE INDEX work_waits_task_idx ON work_waits (org_id, task_id, created_at);
CREATE INDEX work_waits_on_task_idx ON work_waits (org_id, on_task_id) WHERE cleared_at IS NULL;
CREATE INDEX work_waits_on_user_idx ON work_waits (org_id, on_user_id) WHERE cleared_at IS NULL;

-- Which run (or person) is working on a task now. Not the assignee, who is
-- accountable.
CREATE TABLE work_claims (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    task_id TEXT NOT NULL,
    role TEXT NOT NULL CONSTRAINT work_claims_role_slug CHECK (role ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
    holder_kind TEXT NOT NULL,
    run_id TEXT NOT NULL DEFAULT '',
    chat_id TEXT NOT NULL DEFAULT '',
    -- The holding run's workflow, kept for display.
    workflow_name TEXT NOT NULL DEFAULT '',
    -- The person who holds it, or whose run holds it.
    user_id TEXT NOT NULL CHECK (user_id <> ''),
    -- The task's fence number this claim took.
    fence BIGINT NOT NULL CHECK (fence > 0),
    -- A run's claim lapses here unless renewed; a person's never does.
    lease_until TIMESTAMPTZ,
    state TEXT NOT NULL DEFAULT 'active',
    reason TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 500),
    -- Whether a failed or lapsed claim counts toward the three in a row that
    -- block its role; clearing the block turns it off.
    counts_against_limit BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    ended_at TIMESTAMPTZ,
    CONSTRAINT work_claims_holder_kind_known CHECK (holder_kind IN ('person', 'run')),
    CONSTRAINT work_claims_state_known CHECK (state IN ('active', 'done', 'failed', 'released', 'lapsed')),
    CONSTRAINT work_claims_holder_shape CHECK ((holder_kind = 'run') = (run_id <> '')),
    CONSTRAINT work_claims_lease_shape CHECK (state <> 'active' OR (holder_kind = 'run') = (lease_until IS NOT NULL)),
    CONSTRAINT work_claims_ended_shape CHECK ((state = 'active') = (ended_at IS NULL)),
    CONSTRAINT work_claims_org_id_task_fence_key UNIQUE (org_id, task_id, fence),
    CONSTRAINT work_claims_task_same_org_fkey FOREIGN KEY (org_id, task_id)
        REFERENCES work_tasks (org_id, id) ON DELETE CASCADE
);
COMMENT ON CONSTRAINT work_claims_holder_kind_known ON work_claims IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllHolderKinds';
COMMENT ON CONSTRAINT work_claims_state_known ON work_claims IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllClaimStates';
CREATE UNIQUE INDEX work_claims_active_key ON work_claims (org_id, task_id, role) WHERE state = 'active';
CREATE INDEX work_claims_task_role_idx ON work_claims (org_id, task_id, role, fence);
-- The sweep pages every org's active run claims.
CREATE INDEX work_claims_active_run_idx ON work_claims (id) WHERE state = 'active' AND holder_kind = 'run';

-- A link from a task or goal. A link never widens access: what a viewer may
-- not read is shown only as its kind (the service).
CREATE TABLE work_links (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    task_id TEXT,
    goal_id TEXT,
    kind TEXT NOT NULL,
    ref TEXT NOT NULL CHECK (ref <> '' AND length(ref) <= 2048),
    url TEXT NOT NULL DEFAULT '' CHECK (length(url) <= 2048),
    title TEXT NOT NULL DEFAULT '' CHECK (length(title) <= 300),
    created_by_kind TEXT NOT NULL,
    created_by_user_id TEXT NOT NULL,
    created_by_run_id TEXT NOT NULL DEFAULT '',
    created_by_workflow TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT work_links_kind_known CHECK (kind IN ('chat', 'run', 'pull_request', 'release', 'error_issue', 'github_issue', 'linear_issue', 'task', 'url')),
    CONSTRAINT work_links_created_by_kind_known CHECK (created_by_kind IN ('person', 'agent')),
    CONSTRAINT work_links_one_owner CHECK (num_nonnulls(task_id, goal_id) = 1),
    CONSTRAINT work_links_task_same_org_fkey FOREIGN KEY (org_id, task_id)
        REFERENCES work_tasks (org_id, id) ON DELETE CASCADE,
    CONSTRAINT work_links_goal_same_org_fkey FOREIGN KEY (org_id, goal_id)
        REFERENCES work_goals (org_id, id) ON DELETE CASCADE
);
COMMENT ON CONSTRAINT work_links_kind_known ON work_links IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllLinkKinds';
COMMENT ON CONSTRAINT work_links_created_by_kind_known ON work_links IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllAuthorKinds';
CREATE UNIQUE INDEX work_links_task_ref_key ON work_links (org_id, task_id, kind, ref) WHERE task_id IS NOT NULL;
CREATE UNIQUE INDEX work_links_goal_ref_key ON work_links (org_id, goal_id, kind, ref) WHERE goal_id IS NOT NULL;
CREATE INDEX work_links_task_idx ON work_links (org_id, task_id, created_at) WHERE task_id IS NOT NULL;
CREATE INDEX work_links_goal_idx ON work_links (org_id, goal_id, created_at) WHERE goal_id IS NOT NULL;

CREATE TABLE work_comments (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    task_id TEXT,
    goal_id TEXT,
    author_kind TEXT NOT NULL,
    author_user_id TEXT NOT NULL,
    author_run_id TEXT NOT NULL DEFAULT '',
    author_workflow TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL CHECK (btrim(body) <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT work_comments_author_kind_known CHECK (author_kind IN ('person', 'agent')),
    CONSTRAINT work_comments_one_owner CHECK (num_nonnulls(task_id, goal_id) = 1),
    CONSTRAINT work_comments_task_same_org_fkey FOREIGN KEY (org_id, task_id)
        REFERENCES work_tasks (org_id, id) ON DELETE CASCADE,
    CONSTRAINT work_comments_goal_same_org_fkey FOREIGN KEY (org_id, goal_id)
        REFERENCES work_goals (org_id, id) ON DELETE CASCADE
);
COMMENT ON CONSTRAINT work_comments_author_kind_known ON work_comments IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllAuthorKinds';
CREATE INDEX work_comments_task_idx ON work_comments (org_id, task_id, created_at, id) WHERE task_id IS NOT NULL;
CREATE INDEX work_comments_goal_idx ON work_comments (org_id, goal_id, created_at, id) WHERE goal_id IS NOT NULL;

-- Every change, written in its transaction: a task's history, and later the
-- source of task.* triggers. data never names a chat or run.
CREATE TABLE work_events (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    -- Orders events written in one transaction, which share occurred_at.
    seq BIGINT GENERATED ALWAYS AS IDENTITY,
    -- At most one of the two; neither for a change to a lane or a tag.
    task_id TEXT,
    goal_id TEXT,
    type TEXT NOT NULL,
    actor_kind TEXT NOT NULL,
    actor_user_id TEXT NOT NULL DEFAULT '',
    actor_run_id TEXT NOT NULL DEFAULT '',
    actor_workflow TEXT NOT NULL DEFAULT '',
    data JSONB NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(data) = 'object'),
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT work_events_type_known CHECK (type IN (
        'task.created', 'task.updated', 'task.lane_changed', 'task.assigned', 'task.waiting_changed', 'task.commented',
        'task.linked', 'task.unlinked', 'task.claimed', 'task.claim_finished', 'task.claim_released', 'task.claim_failed',
        'goal.created', 'goal.updated', 'goal.commented', 'goal.linked', 'goal.unlinked',
        'lane.created', 'lane.updated', 'lane.deleted', 'lane.reordered',
        'tag.created', 'tag.updated', 'tag.deleted')),
    CONSTRAINT work_events_actor_kind_known CHECK (actor_kind IN ('person', 'agent', 'system')),
    CONSTRAINT work_events_one_subject CHECK (num_nonnulls(task_id, goal_id) <= 1),
    CONSTRAINT work_events_task_same_org_fkey FOREIGN KEY (org_id, task_id)
        REFERENCES work_tasks (org_id, id) ON DELETE CASCADE,
    CONSTRAINT work_events_goal_same_org_fkey FOREIGN KEY (org_id, goal_id)
        REFERENCES work_goals (org_id, id) ON DELETE CASCADE
);
COMMENT ON CONSTRAINT work_events_type_known ON work_events IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllEventTypes';
COMMENT ON CONSTRAINT work_events_actor_kind_known ON work_events IS
    'forge:closed-set github.com/reliant-labs/reliant/internal/work.AllActorKinds';
CREATE INDEX work_events_org_time_idx ON work_events (org_id, occurred_at, seq);
CREATE INDEX work_events_task_idx ON work_events (org_id, task_id, seq) WHERE task_id IS NOT NULL;
CREATE INDEX work_events_goal_idx ON work_events (org_id, goal_id, seq) WHERE goal_id IS NOT NULL;

-- The last task number an org handed out.
CREATE TABLE work_org_counters (
    org_id TEXT PRIMARY KEY CHECK (org_id <> ''),
    last_task_number BIGINT NOT NULL DEFAULT 0 CHECK (last_task_number >= 0)
);
