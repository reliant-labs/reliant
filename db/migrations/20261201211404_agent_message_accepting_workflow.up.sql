-- forge:backward-compatible — nullable receipt field; older writers may omit it.
ALTER TABLE agent_messages ADD COLUMN accepting_workflow_id TEXT;

