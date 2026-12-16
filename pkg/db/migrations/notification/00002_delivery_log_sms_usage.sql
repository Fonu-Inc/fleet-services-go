-- SMS usage detail on the delivery log: why it was sent, segments, prefix-based network, Dotgo's own id.

-- +goose Up
ALTER TABLE notification_delivery_log ADD COLUMN IF NOT EXISTS purpose TEXT NOT NULL DEFAULT '';
ALTER TABLE notification_delivery_log ADD COLUMN IF NOT EXISTS parts INT NOT NULL DEFAULT 0;
ALTER TABLE notification_delivery_log ADD COLUMN IF NOT EXISTS recipient_network TEXT NOT NULL DEFAULT '';
ALTER TABLE notification_delivery_log ADD COLUMN IF NOT EXISTS provider_response_id TEXT NOT NULL DEFAULT '';
