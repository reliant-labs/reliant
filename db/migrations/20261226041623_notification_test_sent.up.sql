-- forge:backward-compatible — one nullable column; the previous release never names it.

-- Migration: notification_test_sent
-- Created: 2026-12-26T04:16:23Z
--
-- When the person last sent themselves a test message through the channel
-- (NotificationService.SendTestNotification): it bounds how often they can.
--
-- Rollback: none needed. The previous release never names the column.

ALTER TABLE notification_channels ADD COLUMN test_sent_at TIMESTAMPTZ;
