# Gmail MCP cutover: authenticated verification and recovery

This is an operator check after deploying the Gmail MCP default tools, not a
claim that anonymous `tools/list` or the fake-server tests prove production auth.
Use a dedicated test mailbox and the **production deployment's Google OAuth
client**, through the normal Reliant UI. Do not put tokens, message bodies or
attachment contents in the release record.

## Before deployment

Record the currently healthy, pre-cutover release and its artifact digests for
rollback. In the Google Cloud project owning the production OAuth client, enable
the Gmail MCP API and configure the client's consent/access settings for that
API and the requested Gmail scopes (`gmail.readonly`, `gmail.compose`,
`gmail.modify`, and the retained `gmail.send`). Keep the existing REST Gmail API
and OAuth redirect URI configured. Check organization policy and test-user
restrictions for the test mailbox. Do not rotate the OAuth client or revoke
existing grants as part of this cutover.

## Post-deploy check: authenticated Gmail round trip

1. Reconnect Gmail in Reliant with the test mailbox, accepting the updated
   consent. Expect a connected account showing that mailbox's address. An older
   grant without `gmail.modify` can require this reconnect; repeated scope or
   authorization errors after reconnect are a failed check.
2. In a fresh chat, load the default Gmail tools. Expect the MCP names such as
   `gmail__search_threads`, `gmail__get_message`, and `gmail__send_message`, not
   the deprecated REST send/search defaults. Search for a uniquely titled test
   message and read it. Expect the correct mailbox's subject/body and message
   identity, with no 401/403 or reconnect loop.
3. Upload a small, non-sensitive file with known bytes to that chat. Ask to send
   it with `gmail__send_message` to the test mailbox, using its chat attachment
   id. Check the recipient and unique subject before approving. Where Google
   requests approval, expect a human-facing prompt and no send before the
   decision. Deny one attempt: expect no delivered message. Repeat and approve:
   expect exactly one delivered message, not a duplicate after resume. If a
   prior Google approval suppresses a prompt, use a fresh test grant/recipient
   that requires one to verify the deny/approve path; record whether it was
   exercised, not an assumed pass.
4. Read the delivered message with `gmail__get_message`, then download its
   attachment with `gmail__attachment_get` using the returned message and
   attachment identifiers. Expect a saved chat attachment; download it from
   Reliant and compare its bytes, filename and MIME type with the original.
   The model should receive an attachment reference, not base64 file contents.
5. Record the deployed release, time, test account identifier, pass/fail for each
   step and sanitized error codes. Any auth failure after reconnect, missing or
   changed attachment, duplicate send, or send despite denial fails the check.
   An unexercised approval path is **not verified**, not a pass. Clean up the
   test mail after recording the outcome.

## Rollback: restore the REST default tool path

If this check fails, stop the smoke test and have the release operator redeploy
(or promote) the recorded healthy **pre-cutover** release by its recorded
artifacts using the normal release rollback procedure. This restores the Gmail
catalog without the MCP default block and with the REST actions no longer
marked deprecated for discovery. Disabling the Google MCP API alone does **not**
restore tool discovery and is not a rollback. Do not revoke tokens or disable the
REST Gmail API: retained REST actions and polling still need them. Keeping the
additional granted scope is safe; no database migration needs reversing.

After rollback, open a fresh chat (old chats can retain loaded MCP tool names).
Verify that default loading offers REST tools `gmail__message_list`,
`gmail__message_get` and `gmail__message_send`; read the test message and send
one plain-text message (no attachment) to the test mailbox. Expect successful
REST calls, with the normal human approval policy still enforced. Do not test
attachments: the pre-cutover release (v1.55.0 or earlier) has no attachment
input on `gmail__message_send` and no `gmail__attachment_get`, so sending and
downloading attachments are unavailable again until the cutover is
redeployed. `gmail__message_get` still lists attachment names. Confirm existing
REST workflow action nodes still run. Do not retry failed sends blindly: check
the mailbox for delivery first. Keep the cutover blocked until Google-side
configuration is corrected and the authenticated round trip passes again.
