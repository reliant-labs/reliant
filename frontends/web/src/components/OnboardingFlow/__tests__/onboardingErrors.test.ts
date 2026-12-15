/**
 * Classifying a failed key validation into an opaque code and a sentence.
 *
 * The cases are the provider bodies keyvalidate.Validate passes through as
 * "Validation failed: <driver error>". The first is verbatim (minus the URL's
 * remedy hint) from a 2026-11-12 desktop sign-up that stopped on this step: a
 * valid OpenRouter key on an account with no credits, which the user was shown
 * as raw JSON.
 */
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";
import { describeKeyError, describeOnboardingFailure, oauthErrorCode } from "../onboardingErrors";

const OPENROUTER_402 =
  'Validation failed: POST "https://openrouter.ai/api/v1/responses": 402 Payment Required ' +
  '{"message":"Insufficient credits. This account never purchased credits. Make sure your key is on the correct account or org, and if so, purchase more at https://openrouter.ai/settings/credits","code":402}';

describe("describeKeyError", () => {
  it("an unfunded OpenRouter key is no-credit, not the raw body", () => {
    const failure = describeKeyError(OPENROUTER_402, "openrouter");
    expect(failure.code).toBe("key_no_credits");
    expect(failure.message).not.toContain("{");
    expect(failure.message).toMatch(/no credit/i);
  });

  it("Anthropic's low-balance 400 is no-credit even though it says invalid_request_error", () => {
    const failure = describeKeyError(
      'Validation failed: 400 Bad Request {"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}',
      "anthropic",
    );
    expect(failure.code).toBe("key_no_credits");
  });

  it("OpenAI's insufficient_quota 429 is no-credit, not a rate limit", () => {
    const failure = describeKeyError(
      'Validation failed: POST "https://api.openai.com/v1/responses": 429 Too Many Requests {"error":{"code":"insufficient_quota"}}',
      "openai",
    );
    expect(failure.code).toBe("key_no_credits");
  });

  it("the server's own verdict is an invalid key", () => {
    expect(describeKeyError("Invalid API key", "anthropic").code).toBe("key_invalid");
  });

  it("a plain 429 is a rate limit", () => {
    expect(
      describeKeyError("Validation failed: 429 Too Many Requests: rate limit reached", "openai").code,
    ).toBe("key_rate_limited");
  });

  it("OpenRouter's data-policy refusal keeps its own code", () => {
    expect(
      describeKeyError("No endpoints found matching your data policy", "openrouter").code,
    ).toBe("key_data_policy");
  });

  it("anything else shows a fixed sentence, never the provider's text, under a generic code", () => {
    const providerBody =
      'Validation failed: 400 Bad Request {"error":{"message":"org acme-corp (ops@acme.test) is suspended"}}';
    const failure = describeKeyError(providerBody, "openai");
    expect(failure).toEqual({
      code: "key_validation_failed",
      message: "Validation failed. Please check your API key.",
    });
    expect(failure.message).not.toContain("acme");
    expect(describeKeyError("", "openai").message).toBe(
      "Validation failed. Please check your API key.",
    );
  });
});

describe("oauthErrorCode", () => {
  it("keeps a code the sign-in hooks declare", () => {
    expect(oauthErrorCode("timeout")).toBe("oauth_timeout");
    expect(oauthErrorCode("token_exchange_failed")).toBe("oauth_token_exchange_failed");
    expect(oauthErrorCode("denied")).toBe("oauth_denied");
  });

  it("never sends a hook value outside the closed list, whatever text it carries", () => {
    for (const leaked of [
      "user@example.com rejected",
      "sk-ant-api03-secret",
      "",
      undefined,
      null,
      42,
    ]) {
      expect(oauthErrorCode(leaked)).toBe("oauth_unknown");
    }
  });
});

describe("describeOnboardingFailure", () => {
  const FALLBACK = "We couldn't finish setting up. Try again.";

  it("shows a refusal's own sentence without the [code] framing ConnectError.message adds", () => {
    const err = new ConnectError("your plan does not include daemon size xl", Code.PermissionDenied);
    // What the steps used to show: err.message.
    expect(err.message).toBe("[permission_denied] your plan does not include daemon size xl");
    expect(describeOnboardingFailure(err, FALLBACK)).toBe("your plan does not include daemon size xl");
  });

  it("uses the fallback when the server was unreachable, timed out or redacted the failure", () => {
    for (const code of [Code.Unavailable, Code.DeadlineExceeded, Code.Internal, Code.Unknown]) {
      const err = new ConnectError("upstream connect error or disconnect/reset before headers", code);
      expect(describeOnboardingFailure(err, FALLBACK)).toBe(FALLBACK);
    }
  });

  it("uses the fallback for the browser's bare network failure", () => {
    expect(describeOnboardingFailure(new TypeError("Failed to fetch"), FALLBACK)).toBe(FALLBACK);
  });

  it("keeps a plain Error's message and falls back for a value with none", () => {
    expect(describeOnboardingFailure(new Error("disk full"), FALLBACK)).toBe("disk full");
    expect(describeOnboardingFailure(undefined, FALLBACK)).toBe(FALLBACK);
  });
});
