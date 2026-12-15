-- forge:backward-compatible — new columns default to false; existing callers and rows retain their behavior.
ALTER TABLE projects ADD COLUMN system_general_chat boolean NOT NULL DEFAULT false;
ALTER TABLE chats ADD COLUMN general_chat boolean NOT NULL DEFAULT false;
