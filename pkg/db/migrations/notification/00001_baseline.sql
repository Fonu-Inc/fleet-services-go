-- Baseline schema for the notification service.
--
-- This is the schema the EnsureSchema methods create, written out in full so a
-- fresh database gets it in one pass, and with every later ADD COLUMN and index
-- restated so a database created by an older binary is upgraded to the same
-- shape. Every statement is idempotent: on a database that already has these
-- objects this file changes nothing.
--
-- Keep in step with the repositories in internal/notification/infrastructure.
-- The equivalence test in pkg/db/migrate compares this file's result against the
-- result of running EnsureSchema.

-- +goose Up

CREATE TABLE IF NOT EXISTS whatsapp_accounts (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL UNIQUE,
    phone_number_id TEXT NOT NULL UNIQUE,
    business_account_id TEXT NOT NULL,
    display_phone_number TEXT NOT NULL DEFAULT '',
    verified_name TEXT NOT NULL DEFAULT '',
    business_name TEXT NOT NULL DEFAULT '',
    encrypted_access_token TEXT NOT NULL,
    access_token_iv TEXT NOT NULL,
    webhook_subscribed_at TIMESTAMPTZ NULL,
    connected_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS whatsapp_conversations (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    driver_phone TEXT NOT NULL,
    driver_name TEXT NOT NULL DEFAULT '',
    last_inbound_message_at TIMESTAMPTZ NULL,
    last_outbound_message_at TIMESTAMPTZ NULL,
    last_template_sent_at TIMESTAMPTZ NULL,
    window_expires_at TIMESTAMPTZ NULL,
    last_message_at TIMESTAMPTZ NULL,
    last_message_preview TEXT NOT NULL DEFAULT '',
    last_message_direction TEXT NOT NULL DEFAULT '',
    last_message_type TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    UNIQUE (tenant_id, driver_phone)
);

CREATE TABLE IF NOT EXISTS whatsapp_conversation_messages (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    conversation_id TEXT NOT NULL REFERENCES whatsapp_conversations(id) ON DELETE CASCADE,
    provider_message_id TEXT NULL UNIQUE,
    direction TEXT NOT NULL,
    message_type TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT '',
    sender_role TEXT NOT NULL DEFAULT '',
    sender_subject TEXT NOT NULL DEFAULT '',
    from_phone TEXT NOT NULL DEFAULT '',
    to_phone TEXT NOT NULL DEFAULT '',
    text_content TEXT NOT NULL DEFAULT '',
    template_name TEXT NOT NULL DEFAULT '',
    media_type TEXT NOT NULL DEFAULT '',
    media_id TEXT NOT NULL DEFAULT '',
    media_link TEXT NOT NULL DEFAULT '',
    caption TEXT NOT NULL DEFAULT '',
    raw_payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS platform_canned_replies (
    id TEXT PRIMARY KEY,
    shortcut TEXT NOT NULL UNIQUE,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS notification_preferences (
    tenant_id TEXT PRIMARY KEY,
    email BOOLEAN NOT NULL DEFAULT TRUE,
    whatsapp BOOLEAN NOT NULL DEFAULT FALSE,
    sms BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS campaigns (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    name TEXT NOT NULL,
    channels JSONB NOT NULL DEFAULT '[]',
    bodies JSONB NOT NULL DEFAULT '{}',
    template_name TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'draft',
    scheduled_for TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    consecutive_refusals INT NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS campaign_recipients (
    id TEXT PRIMARY KEY,
    campaign_id TEXT NOT NULL,
    tenant_id TEXT NOT NULL,
    driver_id TEXT NOT NULL DEFAULT '',
    channel TEXT NOT NULL,
    destination TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'queued',
    provider_message_id TEXT NOT NULL DEFAULT '',
    failure_reason TEXT NOT NULL DEFAULT '',
    sent_at TIMESTAMPTZ NULL,
    delivered_at TIMESTAMPTZ NULL,
    read_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    interrupted BOOLEAN NOT NULL DEFAULT FALSE,
    auto_retried BOOLEAN NOT NULL DEFAULT FALSE
);

CREATE TABLE IF NOT EXISTS campaign_suppressions (
    tenant_id TEXT NOT NULL,
    destination TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (tenant_id, destination)
);

CREATE TABLE IF NOT EXISTS dead_letters (
    id TEXT PRIMARY KEY,
    original_subject TEXT NOT NULL,
    tenant_id TEXT NOT NULL DEFAULT '',
    event_type TEXT NOT NULL DEFAULT '',
    attempts INT NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    failed_at TIMESTAMPTZ NOT NULL,
    envelope JSONB NOT NULL,
    replayed_at TIMESTAMPTZ NULL
);

CREATE TABLE IF NOT EXISTS notification_delivery_log (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    notification_type TEXT NOT NULL DEFAULT 'generic',
    channel TEXT NOT NULL,
    recipient TEXT NOT NULL,
    subject TEXT NOT NULL DEFAULT '',
    content TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'queued',
    provider_message_id TEXT NULL,
    failure_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    delivered_at TIMESTAMPTZ NULL
);

CREATE TABLE IF NOT EXISTS job_instruction_outcomes (
    tenant_id TEXT NOT NULL,
    job_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    driver_id TEXT NOT NULL,
    outcome TEXT NOT NULL,
    channel TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',
    attempts INT NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    next_attempt_at TIMESTAMPTZ NOT NULL,
    claimed_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (tenant_id, job_id, event_id)
);

CREATE TABLE IF NOT EXISTS platform_sms_templates (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    category TEXT NOT NULL DEFAULT 'general',
    content TEXT NOT NULL,
    variables JSONB NOT NULL DEFAULT '[]'::jsonb,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS platform_ivr_prompts (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    category TEXT NOT NULL,
    translations JSONB NOT NULL DEFAULT '{}'::jsonb,
    key_press TEXT NOT NULL DEFAULT '',
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS platform_voice_calls (
    id TEXT PRIMARY KEY,
    provider_call_id TEXT NOT NULL DEFAULT '',
    direction TEXT NOT NULL,
    from_number TEXT NOT NULL DEFAULT '',
    to_number TEXT NOT NULL DEFAULT '',
    contact_name TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    language TEXT NOT NULL DEFAULT 'en',
    started_at TIMESTAMPTZ NOT NULL,
    answered_at TIMESTAMPTZ NULL,
    ended_at TIMESTAMPTZ NULL,
    duration_seconds INTEGER NOT NULL DEFAULT 0,
    recording_url TEXT NOT NULL DEFAULT '',
    notes TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS push_devices (
    token TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    platform TEXT NOT NULL,
    app_version TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    last_seen_at TIMESTAMPTZ NOT NULL
);

-- Columns added after the first release. On a current database these are
-- no-ops; on a database created by an older binary they bring the tables up to
-- the definitions above.
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS quality_rating TEXT NOT NULL DEFAULT '';
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS number_status TEXT NOT NULL DEFAULT '';
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS name_status TEXT NOT NULL DEFAULT '';
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS messaging_limit_tier TEXT NOT NULL DEFAULT '';
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS platform_type TEXT NOT NULL DEFAULT '';
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS coexistence BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS token_status TEXT NOT NULL DEFAULT 'valid';
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS token_expires_at TIMESTAMPTZ NULL;
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS token_never_expires BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS status_error TEXT NOT NULL DEFAULT '';
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS webhook_error TEXT NOT NULL DEFAULT '';
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS register_error TEXT NOT NULL DEFAULT '';
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS registered_at TIMESTAMPTZ NULL;
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS last_checked_at TIMESTAMPTZ NULL;
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS encrypted_pin TEXT NOT NULL DEFAULT '';
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS pin_iv TEXT NOT NULL DEFAULT '';
ALTER TABLE whatsapp_accounts ADD COLUMN IF NOT EXISTS key_id TEXT NOT NULL DEFAULT '';

ALTER TABLE whatsapp_conversations ADD COLUMN IF NOT EXISTS last_read_at TIMESTAMPTZ NULL;
ALTER TABLE whatsapp_conversations ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'open';
ALTER TABLE whatsapp_conversations ADD COLUMN IF NOT EXISTS priority TEXT NOT NULL DEFAULT 'normal';
ALTER TABLE whatsapp_conversations ADD COLUMN IF NOT EXISTS assignee_user_id TEXT NOT NULL DEFAULT '';
ALTER TABLE whatsapp_conversations ADD COLUMN IF NOT EXISTS tags JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE whatsapp_conversations ADD COLUMN IF NOT EXISTS marked_unread BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE whatsapp_conversation_messages ADD COLUMN IF NOT EXISTS client_message_id TEXT NULL;

ALTER TABLE campaigns ADD COLUMN IF NOT EXISTS consecutive_refusals INT NOT NULL DEFAULT 0;

ALTER TABLE campaign_recipients ADD COLUMN IF NOT EXISTS interrupted BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE campaign_recipients ADD COLUMN IF NOT EXISTS auto_retried BOOLEAN NOT NULL DEFAULT FALSE;

CREATE INDEX IF NOT EXISTS idx_whatsapp_accounts_business_account_id ON whatsapp_accounts (business_account_id);

CREATE INDEX IF NOT EXISTS idx_whatsapp_conversations_tenant_last_message_at
    ON whatsapp_conversations (tenant_id, COALESCE(last_message_at, created_at) DESC);

CREATE INDEX IF NOT EXISTS idx_whatsapp_conversations_driver_phone
    ON whatsapp_conversations (driver_phone, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_whatsapp_conversations_tenant_assignee_status
    ON whatsapp_conversations (tenant_id, assignee_user_id, status);

CREATE INDEX IF NOT EXISTS idx_whatsapp_conversation_messages_tenant_conversation_created_at
    ON whatsapp_conversation_messages (tenant_id, conversation_id, created_at ASC);

CREATE UNIQUE INDEX IF NOT EXISTS uq_whatsapp_conversation_messages_tenant_client_message_id
    ON whatsapp_conversation_messages (tenant_id, client_message_id)
    WHERE client_message_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_campaigns_tenant_status ON campaigns (tenant_id, status);

CREATE INDEX IF NOT EXISTS idx_campaign_recipients_campaign ON campaign_recipients (tenant_id, campaign_id);

-- Partial: most rows carry no provider id, and this index exists only to match
-- an incoming receipt back to its recipient.
CREATE UNIQUE INDEX IF NOT EXISTS idx_campaign_recipients_provider_message
    ON campaign_recipients (provider_message_id)
    WHERE provider_message_id <> '';

CREATE INDEX IF NOT EXISTS idx_dead_letters_failed_at ON dead_letters (failed_at DESC);

CREATE INDEX IF NOT EXISTS idx_notification_delivery_log_tenant
    ON notification_delivery_log (tenant_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_notification_delivery_log_type
    ON notification_delivery_log (tenant_id, notification_type, created_at DESC);

-- Delivery state arrives from the provider after the row exists, and it arrives
-- keyed on the provider's own id.
CREATE INDEX IF NOT EXISTS idx_notification_delivery_log_provider_message
    ON notification_delivery_log (provider_message_id);

CREATE INDEX IF NOT EXISTS idx_job_instruction_outcomes_due
    ON job_instruction_outcomes (next_attempt_at) WHERE status = 'pending';

CREATE UNIQUE INDEX IF NOT EXISTS uq_platform_sms_templates_name ON platform_sms_templates (lower(name));

CREATE INDEX IF NOT EXISTS idx_platform_voice_calls_started ON platform_voice_calls (started_at DESC);

CREATE UNIQUE INDEX IF NOT EXISTS uq_platform_voice_calls_provider
    ON platform_voice_calls (provider_call_id) WHERE provider_call_id <> '';

CREATE INDEX IF NOT EXISTS push_devices_tenant_user_idx ON push_devices (tenant_id, user_id);
