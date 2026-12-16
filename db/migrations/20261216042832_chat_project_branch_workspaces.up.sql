-- forge:backward-compatible — adds a nullable column the previous release never names, a trigger that fires only when it is written, and a workflow admission body that locks a superset of the worktrees it locked before; after a rollback the bound branch workspaces are ordinary worktrees judged by their own activity, and the chat's attached projects run in their main checkouts as they did.

-- Migration: chat_project_branch_workspaces
-- Created: 2026-12-16T04:28:32Z
--
-- A chat started on a project group works on a branch PER PROJECT, made on
-- demand: the first edit in a project of a chat that works on branches makes
-- that project's branch workspace, and links it into the chat's group folder
-- in place of the project's main checkout, so a pull request covers only the
-- repositories the chat actually changed.
--
-- Where each binding lives: the primary's is chats.worktree_id, as it always
-- was (every client and daemon reads it); an attached project's is its
-- chat_projects row, below. NULL is the project's main checkout.
ALTER TABLE chat_projects
    ADD COLUMN worktree_id text REFERENCES worktrees (id) ON DELETE SET NULL;

CREATE INDEX chat_projects_worktree ON chat_projects (worktree_id) WHERE worktree_id IS NOT NULL;

COMMENT ON COLUMN chat_projects.worktree_id IS
    'The branch workspace (a worktree of this project) the chat works in for this project; NULL for its main checkout. The primary''s is chats.worktree_id.';

-- A binding is a chat working in the worktree, so it is admitted like the
-- chat's own (recovery_chat_admission) and a spawned thread's
-- (recovery_thread_binding_admission): the chat row first, then both
-- worktrees in stable order, refused while one is finalizing a recovery, and
-- each one's activity generation moved so a reclaim that read it before
-- re-reads it.
CREATE OR REPLACE FUNCTION recovery_chat_project_admission() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE parent_id text; oldwt text; target record;
BEGIN
 IF TG_OP='UPDATE' THEN oldwt := OLD.worktree_id; END IF;
 IF NEW.worktree_id IS NULL AND oldwt IS NULL THEN
   RETURN NEW;
 END IF;
 FOR parent_id IN SELECT id FROM chats WHERE id = NEW.chat_id FOR NO KEY UPDATE LOOP
 END LOOP;
 FOR target IN SELECT id,recovery_finalizing_id FROM worktrees WHERE id IN (NEW.worktree_id,oldwt)
     ORDER BY id FOR NO KEY UPDATE LOOP
   IF target.recovery_finalizing_id IS NOT NULL THEN
     RAISE EXCEPTION 'worktree is finalizing recovery' USING ERRCODE='55P03';
   END IF;
   UPDATE worktrees SET activity_generation=activity_generation+1 WHERE id=target.id;
 END LOOP;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS recovery_chat_project_admission ON chat_projects;
CREATE TRIGGER recovery_chat_project_admission BEFORE INSERT OR UPDATE OF worktree_id ON chat_projects
 FOR EACH ROW EXECUTE FUNCTION recovery_chat_project_admission();

-- 20261031040220_workflow_thread_worktree_admission's body, with the chat's
-- project bindings in the set a starting run locks: every run of the chat
-- works in them too (WorktreeRunActivities counts them the same way).
CREATE OR REPLACE FUNCTION recovery_workflow_admission() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE parent_id text; oldchat text; target record;
BEGIN
 IF NEW.state IN (1,2) OR (NEW.state=3 AND NEW.stop_reason=3) THEN
   IF TG_OP='UPDATE' THEN oldchat := OLD.chat_id; END IF;
   FOR parent_id IN SELECT id FROM chats WHERE id IN (NEW.chat_id,oldchat)
       ORDER BY id FOR NO KEY UPDATE LOOP
   END LOOP;
   FOR target IN SELECT id,recovery_finalizing_id FROM worktrees WHERE id IN (
       SELECT worktree_id FROM chats WHERE id IN (NEW.chat_id,oldchat)
       UNION SELECT worktree_id FROM threads WHERE chat_id IN (NEW.chat_id,oldchat)
       UNION SELECT worktree_id FROM chat_projects WHERE chat_id IN (NEW.chat_id,oldchat)
     ) ORDER BY id FOR NO KEY UPDATE LOOP
     IF target.recovery_finalizing_id IS NOT NULL THEN
       RAISE EXCEPTION 'worktree is finalizing recovery' USING ERRCODE='55P03';
     END IF;
     UPDATE worktrees SET activity_generation=activity_generation+1 WHERE id=target.id;
   END LOOP;
 END IF;
 RETURN NEW;
END $$;
