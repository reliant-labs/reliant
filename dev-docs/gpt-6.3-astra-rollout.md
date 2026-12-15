# GPT-6.3 Astra rollout: live checks and rollback

The catalog and mock tests verify Reliant's selection and request format. They do
not prove real provider acceptance, entitlement, or tool and image handling.
Before promoting a build with GPT-6.3 Astra, the release operator runs the checks
below on the candidate backend with real provider connections, then repeats them
after production promotion. The public `preview` site uses fixtures and cannot
run this check. Record each route's result in the release record or PR #4486.

## Run the authenticated smoke check

Use a test account and a disposable project with an active machine. Use only
synthetic data. For each row, open a separate chat in Reliant and pick **GPT-6.3
Astra** under the named connection. Use `xhigh` where the connection offers it
(the Powerful tier's effort); otherwise use a fixed effort it offers. Do not
send raw provider requests: the point is to exercise Reliant's request and replay
code as well as upstream entitlement.

| Connection | Explicit model | Expected upstream model |
| --- | --- | --- |
| ChatGPT sign-in, with a Codex account that has Astra access | `gpt-6.3-astra@codex` | `gpt-6.3-astra` |
| OpenAI API key with Astra access | `gpt-6.3-astra@openai` | `gpt-6.3-astra` |
| OpenRouter API key with Astra access | `gpt-6.3-astra@openrouter` | `openai/gpt-6.3-astra` |

1. In the project, create `astra-rollout.txt` with a unique, non-secret string
   that is not in the prompt. Ask the model to use the `view` tool on that file
   and return the exact string. Expect a real tool call and result in the chat,
   then a streamed final answer containing that string. A text answer without
   the tool round-trip does not pass.
2. Attach a PNG made for the test, such as a red triangle on a blue background,
   named `smoke.png`. Ask for the shape and its foreground and background
   colors without describing them in the prompt. Expect the correct description
   without a file or shell tool, proving the attachment reached the model as an
   image. The turn must finish without a provider error.
3. In the chat trace, confirm `gen_ai.provider.name` and `gen_ai.request.model`
   for the chat turn, not the auxiliary title/compaction calls. Use the request
   ID (`gen_ai.response.id`, if present) to correlate provider-side evidence
   when available. For Codex, also check worker logs for `[Codex] Served model
   differs from requested model` for that request. The trace can populate
   `gen_ai.response.model` from the request, so that field alone is not proof
   of which model the provider served. A confirmed substitution to another
   model or provider is not a pass. Record route, deployed version, chat/trace
   ID and verdict, but no keys, tokens or request bodies.

Also check **Powerful** in a test profile with Codex as the only connected
provider and no tier override. On an entitled account it should select Astra
6.3. On a connection whose catalog omits Astra 6.3 but still lists Astra 6.2,
Astra 6.3 should be absent from the picker and Powerful should complete a turn
on `gpt-6.2-astra@codex`. If no entitled credential is available or the route
is blocked by rollout, quota or authentication, mark it **not verified** and
hold promotion rather than treating the missing access as a request-format
failure or a pass.

## Roll back the default if compatibility fails

Hold the candidate if any required check does not pass. If production has
already been promoted and an entitled connection rejects the Reliant request,
serves the wrong model, or breaks the tool or image check, open a small rollback
PR from `main`:

1. In `internal/llm/models/definitions/models.yaml`, remove the `gpt-6.3-astra`
   row from `tags.powerful`. Leave the `gpt-6.2-astra` row at `xhigh` in its
   existing position, after Fable and ahead of older Astra models. Remove the
   6.3 row from `tags.reasoning` as well so the unverified route can't be picked
   automatically there. Keep the model ID registered so explicit selections on
   working connections remain valid. Until the rollback ships, affected users
   can pick GPT-6.2 Astra directly in their chat.
2. Restore the previous tier expectations in the model registry and catalog
   tests. Regenerate the model reference with `task generate:docs:models` and
   `task generate:docs:mintlify-reference`. Run
   `task test:short -- ./internal/llm/models/... ./internal/handlers/catalog/...`
   and confirm Codex and OpenAI API keys both resolve Powerful to GPT-6.2 Astra.
3. Ship the rollback through the [normal PR and release train](merge-and-release-gates.md#in-brief-landing-a-pr-and-testing-rules-from-the-repo-notes).
   After promotion, re-run the Powerful check and confirm a GPT-6.2 Astra
   tool round-trip on the affected connection. No migration or credential
   change is needed.

This rolls back automatic selection. If the regression also affects explicit
selections or older models that share the same driver, open a separate fix for
that path; changing a tier cannot repair a broken request format.
