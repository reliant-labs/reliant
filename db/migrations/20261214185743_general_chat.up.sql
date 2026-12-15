-- forge:backward-compatible — new columns default to false; existing callers and rows retain their behavior.
ALTER TABLE projects ADD COLUMN system_general_chat boolean NOT NULL DEFAULT false;
ALTER TABLE chats ADD COLUMN general_chat boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX projects_one_general_chat_per_user_org
    ON projects (user_id, COALESCE(org_id, '')) WHERE system_general_chat;
