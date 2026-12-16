// Copyright (c) 2026 Reliant Labs

/**
 * The group world's storage story (fixtures/shop/groupWorld.ts): per-app
 * tweaks (multiApp.ts groupTweak, registered when this module loads) and
 * overlays for reads the multi-app scenario does not route (`overlays`).
 * Both worlds load it: one app (shop, all its services) and the split group.
 *
 * Every app keeps the shop story's `uploads` bucket (staging and prod), and
 * shop has a second, `assets`, of its own: so shop alone already has two
 * (the Storage page's bucket switcher), and the group has four, the name
 * every app uses shown `app/uploads`.
 */

import { clone, create, type DescMethod } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { BrowsableBucketSchema, ObjectPreviewKind, StorageBrowserService, type ListBrowsableBucketsResponse } from "@/gen/controlplane/services/storage_browser/v1/storage_browser_pb";

import { answering } from "../../overlay";
import type { FixturePack } from "../../transport";
import { SAMPLE_IMAGE_URL } from "../handlers/storage";
import { groupTweak, multiAppScenario } from "../multiApp";

/** shop's second bucket: its storefront's static assets. */
const ASSETS = "assets";

const FILES: Readonly<Record<string, { type: string; size: bigint; text?: string }>> = {
  "logo.svg": { type: "image/svg+xml", size: 2_310n },
  "hero.webp": { type: "image/webp", size: 184_204n },
  "robots.txt": { type: "text/plain", size: 46n, text: "User-agent: *\nAllow: /\nSitemap: /sitemap.xml\n" },
  "fonts/inter-var.woff2": { type: "font/woff2", size: 326_412n },
};

const kindOf = (key: string) => (FILES[key]!.type.startsWith("image/") ? ObjectPreviewKind.IMAGE : FILES[key]!.text !== undefined ? ObjectPreviewKind.TEXT : ObjectPreviewKind.UNSPECIFIED);

function file(key: string): string {
  if (!Object.hasOwn(FILES, key)) throw new ConnectError("No such sample file.", Code.NotFound);
  return key;
}

groupTweak(
  StorageBrowserService,
  "ListBrowsableBuckets",
  (_app, answer) => {
    const res = answer as ListBrowsableBucketsResponse;
    const uploads = res.buckets[0];
    if (uploads && !res.buckets.some((bucket) => bucket.name === ASSETS)) res.buckets.push(Object.assign(clone(BrowsableBucketSchema, uploads), { name: ASSETS, publicRead: true }));
    return answer;
  },
  (app) => app.app === "shop",
);

export function overlays({ split }: { split: boolean }): FixturePack[] {
  // The multi-app scenario's own handler for a method: what the world answers for every other bucket.
  let handlers: Record<string, (req: unknown) => unknown> | undefined;
  const below = (method: DescMethod, request: unknown) => {
    handlers ??= multiAppScenario(undefined, undefined, { split }).handlers as unknown as Record<string, (req: unknown) => unknown>;
    return handlers[`${method.parent.typeName}/${method.name}`]!(request);
  };
  const reads = StorageBrowserService.method;
  return [
    answering("group-world-storage.assets", [reads.listObjects, reads.getObjectMetadata, reads.previewObject], (method, request) => {
      const req = request as { bucket: string; key: string; prefix?: string };
      if (req.bucket !== ASSETS) return below(method, request);
      switch (method.name) {
        case "ListObjects": {
          const prefix = req.prefix ?? "";
          const keys = Object.keys(FILES).filter((key) => key.startsWith(prefix));
          const prefixes = [...new Set(keys.map((key) => key.slice(prefix.length)).filter((rest) => rest.includes("/")).map((rest) => `${prefix}${rest.slice(0, rest.indexOf("/") + 1)}`))];
          const objects = keys.filter((key) => !key.slice(prefix.length).includes("/")).map((key) => ({ key, size: FILES[key]!.size, etag: "synthetic-sample" }));
          return create(method.output, { prefixes, objects, nextPageToken: "" } as never);
        }
        case "GetObjectMetadata": {
          const key = file(req.key);
          return create(method.output, { object: { key, size: FILES[key]!.size, contentType: FILES[key]!.type, etag: "synthetic-sample", metadata: { source: "public-demo-fixtures" }, preview: kindOf(key) } } as never);
        }
        default: {
          const key = file(req.key);
          const spec = FILES[key]!;
          if (kindOf(key) === ObjectPreviewKind.IMAGE) return create(method.output, { kind: ObjectPreviewKind.IMAGE, contentType: spec.type, size: spec.size, body: { case: "image", value: { url: SAMPLE_IMAGE_URL } } } as never);
          return create(method.output, { kind: kindOf(key), contentType: spec.type, size: spec.size, body: { case: "content", value: new TextEncoder().encode(spec.text ?? "") } } as never);
        }
      }
    }),
  ];
}
