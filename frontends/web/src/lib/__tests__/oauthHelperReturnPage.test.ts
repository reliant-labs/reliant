/**
 * The relay page a navigated (Safari) provider sign-in comes back to:
 * public/oauth-helper-return.js, run here as shipped.
 *
 * It holds an authorization code in its fragment, so what it must do is
 * narrow: take the code out of the address bar, hand the result to the tab
 * that started the sign-in, and close.
 */
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { OAUTH_HELPER_CHANNEL, OAUTH_HELPER_RESULT_TYPE, OAUTH_HELPER_RETURN_PATH } from "../oauth-helper-navigation";

const SCRIPT = readFileSync(resolve(__dirname, "../../../public/oauth-helper-return.js"), "utf8");
const PAGE = readFileSync(resolve(__dirname, "../../../public/oauth-helper-return.html"), "utf8");

describe("oauth-helper-return relay page", () => {
  let opener: BroadcastChannel;
  let received: Record<string, unknown>[];
  // BroadcastChannel reaches every vitest worker, and other suites post on
  // this channel too: each test only counts messages carrying its own state.
  let state: string;
  let close: ReturnType<typeof vi.spyOn>;

  beforeEach(() => {
    document.body.innerHTML = '<h1 id="title"></h1><p id="detail"></p>';
    received = [];
    state = `relay-${crypto.randomUUID()}`;
    opener = new BroadcastChannel(OAUTH_HELPER_CHANNEL);
    opener.onmessage = (e) => {
      if (e.data?.state === state) received.push(e.data);
    };
    close = vi.spyOn(window, "close").mockImplementation(() => {});
  });
  afterEach(() => {
    opener.close();
    close.mockRestore();
    window.history.replaceState(null, "", "/");
  });

  const land = (fragment: string) => {
    window.history.replaceState(null, "", `${OAUTH_HELPER_RETURN_PATH}#${fragment}`);
    new Function(SCRIPT)();
  };

  it("hands the code to the waiting tab, clears it from the address bar, and closes", async () => {
    land(`code=the-code&state=${state}&redirect_uri=http%3A%2F%2Flocalhost%3A54545%2Fcallback`);

    expect(window.location.hash).toBe("");
    expect(window.location.pathname).toBe(OAUTH_HELPER_RETURN_PATH);
    await vi.waitFor(() => expect(received).toHaveLength(1));
    expect(received[0]).toEqual({
      type: OAUTH_HELPER_RESULT_TYPE,
      code: "the-code",
      state,
      redirect_uri: "http://localhost:54545/callback",
    });
    expect(close).toHaveBeenCalled();
  });

  it("relays an error, and shows it in case the tab cannot close", async () => {
    land(`state=${state}&error=access_denied&error_description=Denied`);

    await vi.waitFor(() => expect(received).toHaveLength(1));
    expect(received[0]).toMatchObject({ state, error: "access_denied", error_description: "Denied" });
    expect(document.getElementById("detail")?.textContent).toBe("Denied");
  });

  it("is served at the path the helper redirects to, and loads its script from this origin", () => {
    expect(OAUTH_HELPER_RETURN_PATH).toBe("/oauth-helper-return.html");
    expect(PAGE).toContain('<script src="/oauth-helper-return.js"></script>');
  });
});
