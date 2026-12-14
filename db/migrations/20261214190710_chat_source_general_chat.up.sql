-- forge:backward-compatible — nullable metadata and an appended view column leave old readers and writers unchanged.
ALTER TABLE chats ADD COLUMN source_general_chat_id text REFERENCES chats(id) ON DELETE SET NULL;

DO $$
DECLARE definition text;
BEGIN
    SELECT pg_get_viewdef('chats_with_activity'::regclass, true) INTO definition;
    EXECUTE format('CREATE OR REPLACE VIEW chats_with_activity AS SELECT existing.*, c.source_general_chat_id FROM (%s) existing JOIN chats c ON c.id = existing.id', regexp_replace(definition, ';[[:space:]]*$', ''));
END $$;
