# Linear loop guard: live verification

These checks require a released deployment with Linear enabled, a disposable
Linear issue and a human operator. Constructed fixtures do not prove Linear's
Markdown rewriting or automation behavior. Do not enable unattended writers
until every check passes. Record the release, workspace, issue UUID, run IDs,
delivery IDs and trigger-history outcomes; do not record credentials.

1. In an isolated verification deployment, connect a test workspace and enable
   a workflow listening on `comment.created` whose only write is one
   `linear/comment.create@1` reply, using the default origin filter. Give the
   reply a unique marker and Markdown containing a mention, a link and multiple
   lines. Subscribe only to the disposable team's events. Keep the workflow's
   automation history open.
2. To exercise the race rather than only the completed-ID match, have the
   operator hold the **mutation response** after Linear accepts it but before
   the worker receives it. For example, use a trusted HTTPS interception proxy
   on the isolated worker (`HTTPS_PROXY` and its test CA), pause responses for
   `api.linear.app/graphql`, let the initial `issue.get` response through, then
   hold the response to `commentCreate`. Do not proxy the webhook receiver or
   pause the worker: webhook intake must continue. Never capture production
   credentials. If the response cannot be held, the race check is **not
   verified**, not passed.
3. Post a human seed comment. While the mutation response is held, confirm the
   reply exists in Linear and its webhook arrives. History must show one
   launched seed run and a **skipped** reply naming that run with an **intent
   match**, with no second writer run. Compare the actual delivered body with
   the sent Markdown. Release the response; a subsequent human comment with
   identical text must launch a new run, not be mistaken for the completed
   reply. Disable the test writer immediately after this check.
4. For the update check, enable a test workflow on `issue.state_changed`,
   `issue.labeled`, `issue.assigned` and `issue.updated` that makes one
   `linear/issue.update@1` setting a known state, label and assignee. Configure
   a Linear automation on the disposable team so this update also adds a
   **different** label or changes another field. First confirm the automation
   works manually. Run the workflow once and inspect every resulting history
   entry and the actual Linear delivery: the requested state, label and
   assignee echoes must be **skipped**, naming the writer with an **intent
   match**. Additional automation changes not requested by the write must
   remain eligible to launch (or have a separate, explicitly configured filter
   reason), never be attributed to the writer merely because they share an
   issue or delivery. Confirm a later manual change also launches. Stop the
   test workflow before allowing eligible automation events to write again.

5. For the creation check, enable a test workflow on `issue.created` for the
   disposable team whose only write is one `linear/issue.create@1` into that
   team, with one label. Create a seed issue by hand. History must show one
   launched seed run, then `issue.created` and `issue.labeled` for the run's own
   issue **skipped**, naming that run, with no second writer run. Confirm the
   created issue's id in the delivery is the one the step's output gives:
   Reliant chooses it, and both the loop guard and a retried step depend on
   Linear keeping it. Disable the test writer immediately after this check.

## If a check fails: rollback

If the reply launches another writer, another
workspace's event is suppressed, a requested echo is unattributed, or an extra
automation change is wrongly suppressed, stop immediately. Run
`reliant trigger disable <trigger-id>` for **every** affected Linear writing
automation (use `reliant trigger list --all` to inventory them), stop any
already-launched writer runs in their chat controls, and disable the test
Linear automation. Verify new deliveries no longer launch those writers;
disabling a trigger alone does not cancel existing runs. Keep them disabled
while investigating the recorded deliveries. If necessary, the release
operator can restore the previous known-good release through the normal
release rollback process; keep Linear writers disabled on that release too
until these checks pass. Re-enablement is a human decision, not an automatic
retry. Restore the isolated worker's proxy settings and remove captured test
traffic after verification.

To stop every Linear event at once instead, unset
`RELIANT_LINEAR_WEBHOOK_SECRET` in the environment and deploy: the receiver then
accepts no Linear delivery. Reverting the loop guard's PR alone is not a
rollback: Linear triggers keep firing, and nothing recognises a workflow's own
writes any more.
