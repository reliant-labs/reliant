// @vitest-environment jsdom
// Part of @reliantlabs/forge-web-runtime — the web twin of forge/pkg.
//
// RuntimeShell turns the release handshake's update announcement into a toast
// through the app's own toast renderer, beside the app's own toasts, and
// never reloads by itself.
import { createClient, createRouterTransport } from "@connectrpc/connect";
import { create, createFileRegistry } from "@bufbuild/protobuf";
import { FileDescriptorProtoSchema } from "@bufbuild/protobuf/wkt";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import { RuntimeShell, updateAvailableToast } from "./providers.js";
import { releaseInterceptor, resetReleaseHandshakeForTest } from "./release.js";

import type { RuntimeToast, RuntimeToastSink } from "./toast-host.js";

(
  globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true;

const cleanups: Array<() => void> = [];
afterEach(() => {
  for (const cleanup of cleanups.splice(0)) cleanup();
  resetReleaseHandshakeForTest();
});

const auth = {
  user: null,
  isAuthenticated: false,
  isLoading: false,
  getToken: async () => null,
};

/** Mounts a shell whose toast renderer records what it is asked to show. */
async function mountShell(appToasts?: (sink: RuntimeToastSink) => void) {
  const shown: RuntimeToast[][] = [];
  const container = document.createElement("div");
  const root = createRoot(container);
  cleanups.push(() => act(() => root.unmount()));
  const subscribe = (sink: RuntimeToastSink) => {
    appToasts?.(sink);
    return () => {};
  };
  await act(async () => {
    root.render(
      <RuntimeShell
        auth={auth}
        toast={{
          subscribe,
          render: ({ toasts }) => {
            shown.push(toasts);
            return null;
          },
        }}
      >
        <p>app</p>
      </RuntimeShell>,
    );
  });
  return () => shown[shown.length - 1] ?? [];
}

/** One call through the release handshake to a service on another release. */
async function callNewerService(): Promise<void> {
  const registry = createFileRegistry(
    create(FileDescriptorProtoSchema, {
      name: "shell_test.proto",
      package: "shell.v1",
      syntax: "proto3",
      messageType: [{ name: "Req" }, { name: "Res" }],
      service: [
        {
          name: "S",
          method: [
            {
              name: "Ping",
              inputType: ".shell.v1.Req",
              outputType: ".shell.v1.Res",
            },
          ],
        },
      ],
    }),
    () => undefined,
  );
  const svc = registry.getService("shell.v1.S")!;
  const transport = createRouterTransport(
    (router) => {
      router.service(svc, {
        ping: (_req: unknown, ctx: { responseHeader: Headers }) => {
          ctx.responseHeader.set("x-forge-release", "r31");
          return {};
        },
      } as never);
    },
    {
      transport: {
        interceptors: [
          releaseInterceptor({ release: "r30", crossOrigin: true }),
        ],
      },
    },
  );
  await (
    createClient(svc, transport) as unknown as {
      ping(r: object): Promise<unknown>;
    }
  ).ping({});
}

describe("RuntimeShell", () => {
  it("shows an update-available toast beside the app's own, with a Reload action", async () => {
    const reload = vi.fn();
    vi.stubGlobal("location", {
      href: "https://in-memory/",
      origin: "https://in-memory",
      reload,
    });
    cleanups.push(() => vi.unstubAllGlobals());
    const latest = await mountShell((sink) =>
      sink.onShow({ message: "saved" }),
    );

    await act(async () => {
      await callNewerService();
    });

    const toasts = latest();
    expect(toasts.map((t) => t.message)).toEqual([
      "saved",
      "A new version of this app is available. Reload the page to update.",
    ]);
    expect(reload).not.toHaveBeenCalled();
    toasts[1]?.action?.onClick();
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("says the page is out of date when the server refused it", () => {
    const t = updateAvailableToast({
      current: "r10",
      available: "r40",
      reason: "client_outdated",
    });
    expect(t.variant).toBe("warning");
    expect(t.message).toMatch(/out of date/);
    expect(t.action?.label).toBe("Reload");
  });
});
