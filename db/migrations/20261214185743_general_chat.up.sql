-- forge:backward-compatible — new columns default to false; existing callers and rows retain their behavior. The view gains one appended column.
ALTER TABLE projects ADD COLUMN system_general_chat boolean NOT NULL DEFAULT false;
ALTER TABLE chats ADD COLUMN general_chat boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX projects_one_general_chat_per_user_org
    ON projects (user_id, COALESCE(org_id, '')) WHERE system_general_chat;

-- Keep the existing view's columns, definitions and order intact. Appending the
-- marker lets all chat read paths return the persisted value.
DO $$
DECLARE definition text;
BEGIN
    SELECT pg_get_viewdef('chats_with_activity'::regclass, true) INTO definition;
    EXECUTE format('CREATE OR REPLACE VIEW chats_with_activity AS SELECT existing.*, c.general_chat FROM (%s) existing JOIN chats c ON c.id = existing.id', regexp_replace(definition, ';[[:space:]]*$', ''));
END $$;
