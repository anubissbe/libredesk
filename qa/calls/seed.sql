-- Apply after install and upgrade to a disposable database.
BEGIN;

DO $$
BEGIN
    IF current_database() <> 'libredesk_calls_test' THEN
        RAISE EXCEPTION 'Call QA fixtures require the libredesk_calls_test database';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM roles WHERE name = 'Agent') THEN
        RAISE EXCEPTION 'Install the LibreDesk schema before seeding call QA fixtures';
    END IF;
END;
$$;

INSERT INTO users (type, email, first_name, last_name, password)
SELECT 'agent', 'calls-qa-0' || number || '@example.test', 'Call QA',
       '0' || number, '$2y$10$du4ksOM3JrCh6iGqkTS15.A4fPA5GltDi9Lbo9csRJorVIufkjYam'
FROM generate_series(1, 4) AS number
ON CONFLICT (email) WHERE type = 'agent' AND deleted_at IS NULL DO NOTHING;

INSERT INTO user_roles (user_id, role_id)
SELECT users.id, roles.id
FROM users CROSS JOIN roles
WHERE users.type = 'agent' AND users.deleted_at IS NULL
  AND users.email IN (
      'calls-qa-01@example.test', 'calls-qa-02@example.test',
      'calls-qa-03@example.test', 'calls-qa-04@example.test'
  )
  AND roles.name = 'Agent'
ON CONFLICT (user_id, role_id) DO NOTHING;

INSERT INTO users (type, email, first_name, last_name)
VALUES ('contact', 'calls-qa-customer@example.test', 'Call QA', 'Customer')
ON CONFLICT DO NOTHING;

-- Live chat supplies an empty sender string on creation. The inbox reader
-- decodes this column into a non-nullable Go string even on non-mail inboxes.
INSERT INTO inboxes (uuid, name, channel, "from", config)
VALUES ('40db5a8b-14f4-4c98-b52d-df18a7efd390', 'Call QA Inbox', 'livechat', '',
    '{"brand_name":"Support","theme":"light","language":"en-US","session_duration":"4h",
      "visitors":{"allow_start_conversation":true,"start_conversation_button_text":"Ask for support"},
      "users":{"allow_start_conversation":true,"start_conversation_button_text":"Ask for support"}}'::jsonb)
ON CONFLICT (uuid) DO UPDATE SET "from" = EXCLUDED."from"
WHERE inboxes."from" IS NULL AND inboxes.channel = 'livechat';

INSERT INTO conversations (
    uuid, inbox_id, contact_id, assigned_user_id, status_id, subject,
    last_message_at, last_message, last_message_sender, last_message_sender_id
)
SELECT 'b34b2b06-49c0-493e-aa07-223b91db6702', inbox.id, customer.id, agent.id, status.id,
       'Call QA Guest Ticket', NOW(), 'Synthetic guest ticket for call testing.', 'contact', customer.id
FROM inboxes AS inbox
CROSS JOIN users AS customer
CROSS JOIN users AS agent
CROSS JOIN conversation_statuses AS status
WHERE inbox.uuid = '40db5a8b-14f4-4c98-b52d-df18a7efd390'
  AND customer.type = 'contact' AND customer.deleted_at IS NULL
  AND customer.email = 'calls-qa-customer@example.test'
  AND agent.type = 'agent' AND agent.deleted_at IS NULL
  AND agent.email = 'calls-qa-01@example.test'
  AND status.name = 'Open'
ON CONFLICT (uuid) DO NOTHING;

INSERT INTO conversation_messages (
    uuid, type, status, conversation_id, content_type, content, text_content, sender_id, sender_type
)
SELECT '36fc13e8-0c55-43d2-8dda-57d7aef62568', 'incoming', 'received', id,
       'text', 'Synthetic guest ticket for call testing.', 'Synthetic guest ticket for call testing.',
       contact_id, 'contact'
FROM conversations
WHERE uuid = 'b34b2b06-49c0-493e-aa07-223b91db6702'
ON CONFLICT (uuid) DO NOTHING;

COMMIT;
