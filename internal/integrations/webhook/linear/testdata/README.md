# Linear webhook fixtures

CONSTRUCTED, not recorded. Each body was written by hand from Linear's documented webhook
payload (linear.app/developers/webhooks) and its webhook payload types in Linear's GraphQL
schema (IssueWebhookPayload, CommentWebhookPayload with IssueChildWebhookPayload,
OAuthAppWebhookPayload), on 2026-12-23. No body came from a real Linear workspace: every id is
made up, the people are "Test Author" and "Test Assignee" at example.com.

A file is named `<Linear-Event header>.<action>[.<case>].json`. Every one carries
`webhookTimestamp` 1766476800000 (2025-12-23T08:00:00Z); tests sign them and set the receive
time themselves.
