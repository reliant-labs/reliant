// Copyright (c) 2025 Reliant Labs

/**
 * The environment Overview's Promotions card: the environment's promotion
 * ledger as a table, newest first — every promotion, whole-release and
 * scoped, for every workload: the release, who and when, the checks, the
 * health verdict it recorded, rollbacks marked, and what it replaced. One
 * line a row (the console's table density); the bundle it applied is a short
 * digest whose full form, and every artifact it pinned, are on hover.
 *
 * Built from three reads the console already shares — this environment's
 * ListPromotions (its own id, so no other project's rows), the release list
 * (cut order, which is what judges a rollback) and the promoters' names —
 * and nothing per row: the rollout, the objects and what changed are on the
 * release page each row links to.
 */

import { useMemo, useState } from "react";

import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tag from "@/components/forge-ui/tag";
import { useEnvPromotions, useProjectReleases } from "@/hooks/release-queries";
import { PROMOTIONS_PAGE } from "@/services/forge/releases";

import { envPromotionRows, REST, type EnvPromotionRow, type TargetMove } from "../Releases/envPromotionsModel";
import { cn } from "@/lib/utils";

import ConsoleSection from "../Console/parts/ConsoleSection";
import { PromotionHealthMark } from "../Releases/PromotionItem";
import { Ago, ChecksMark, INK_BUTTON, INK_LINK, scopedLabel } from "../Releases/releaseParts";
import { shortVersion } from "../Releases/releaseModel";
import { usePromoterNames } from "../Releases/useReleaseData";

/** How many promotions the card lists before "Show all". */
export const PROMOTIONS_SHOWN = 10;

export interface EnvPromotionsProps {
  /** The forge project: whose releases and promoters these are. */
  project: string;
  env: { id: string; name: string };
  releaseHref: (version: string) => string;
  /** The project's Releases page, scoped to this environment. */
  releasesHref: string;
}

export function EnvPromotions({ project, env, releaseHref, releasesHref }: EnvPromotionsProps) {
  const ledger = useEnvPromotions(useMemo(() => [env.id], [env.id])).get(env.id);
  const releases = useProjectReleases(project);
  const names = usePromoterNames(project);
  // Keyed on the env, like the ledger read: switching environments while the
  // page stays mounted starts the new one collapsed, on its own rows.
  const [expandedFor, setExpandedFor] = useState<string | null>(null);
  const all = expandedFor === env.id;

  const rows = useMemo(() => {
    const rank = new Map((releases.data ?? []).map((release, index) => [release.version, index]));
    return envPromotionRows(ledger?.data ?? [], rank, names);
  }, [ledger?.data, releases.data, names]);
  const loaded = ledger?.data?.length ?? 0;
  const shown = all ? rows : rows.slice(0, PROMOTIONS_SHOWN);

  const listed = !(ledger?.isLoading || (!ledger?.data && !ledger?.error)) && !(ledger?.error && !ledger.data) && rows.length > 0;
  return (
    <ConsoleSection
      title="Promotions"
      meta={listed ? "newest first" : undefined}
      actions={
        <Link href={releasesHref} className={`${INK_LINK} text-ui`} data-testid="env-promotions-releases">
          Releases
        </Link>
      }
      flush={listed}
      testId="env-promotions"
    >
      {ledger?.isLoading || (!ledger?.data && !ledger?.error) ? (
        <div aria-busy="true" data-testid="env-promotions-loading">
          <span className="sr-only">Loading {env.name}&apos;s promotions…</span>
          <SkeletonLoader variant="list-item" count={3} />
        </div>
      ) : ledger?.error && !ledger.data ? (
        <p className="text-ui text-ink-muted" role="status" data-testid="env-promotions-failed">
          {env.name}&apos;s promotion ledger could not be read right now. It retries on its own; the{" "}
          <Link href={releasesHref} className={INK_LINK}>
            Releases page
          </Link>{" "}
          reads the same ledger.
        </p>
      ) : rows.length === 0 ? (
        <p className="text-ui text-ink-muted" data-testid="env-promotions-empty">
          Nothing has been promoted to {env.name} yet. <code className="font-mono text-ink">forge env deploy {env.name}</code> records the first promotion.
        </p>
      ) : (
        <div>
          {!!releases.error && !releases.data && (
            <p className="px-3 pb-2 text-meta text-ink-muted" data-testid="env-promotions-unranked">
              Rollbacks are not marked: the release list, whose cut order judges them, could not be read.
            </p>
          )}
          <div className="overflow-x-auto">
            <table className="w-full min-w-[48rem] border-collapse" aria-label={`Promotions in ${env.name}`}>
              <thead>
                <tr className="border-b border-border">
                  <th className={TH}>Release</th>
                  <th className={TH}>Deploy</th>
                  <th className={TH}>By</th>
                  <th className={TH}>Checks</th>
                  <th className={TH}>Health</th>
                  <th className={cn(TH, "w-full")}>What changed</th>
                  <th className={TH}>Bundle</th>
                </tr>
              </thead>
              <tbody>
                {shown.map((row) => (
                  <EnvPromotionRow key={row.id} row={row} releaseHref={releaseHref} />
                ))}
              </tbody>
            </table>
          </div>
          {(rows.length > shown.length || loaded >= PROMOTIONS_PAGE) && (
            <p className="border-t border-border-subtle px-3 py-2.5 text-meta text-ink-muted" data-testid="env-promotions-more">
              {rows.length > shown.length && (
                <>
                  The {shown.length} newest of {rows.length} loaded.{" "}
                  <button type="button" className={INK_BUTTON} onClick={() => setExpandedFor(env.id)} data-testid="env-promotions-show-all">
                    Show all {rows.length}
                  </button>
                  {loaded >= PROMOTIONS_PAGE ? " " : null}
                </>
              )}
              {loaded >= PROMOTIONS_PAGE && (
                <span data-testid="env-promotions-truncated">
                  Only the newest {PROMOTIONS_PAGE} promotions are loaded, so {env.name}&apos;s ledger may hold older ones; each release keeps its full record on the{" "}
                  <Link href={releasesHref} className={INK_LINK}>
                    Releases page
                  </Link>
                  .
                </span>
              )}
            </p>
          )}
        </div>
      )}
    </ConsoleSection>
  );
}

const TH = "h-[var(--table-head-h,2.25rem)] px-3 text-left text-meta font-medium text-ink-muted whitespace-nowrap";
const TD = "h-[var(--table-row-h)] px-3 align-middle text-ui whitespace-nowrap";

/** A component's name in a sentence: a whole-release deploy's remainder is "the rest". */
function targetName(target: string): string {
  return target === REST ? "the rest" : target;
}

/** How one move reads: "rolled back from v1.42", "the same release again", "replaced v1.40". */
function moveWords(move: TargetMove): string {
  const from = move.from ? shortVersion(move.from) : null;
  switch (move.change) {
    case "rollback":
      return `rolled back from ${from}`;
    case "redeploy":
      return "the same release again";
    case "first":
      return "";
    default:
      return `replaced ${from}`;
  }
}

/**
 * What the promotion replaced. When every component moved the same way from
 * the same release, one phrase; otherwise one per way, naming its components
 * ("rolled back from v1.42: api · the same release again: web"), so a mixed
 * deploy never reads as a blanket redeploy or a whole rollback.
 */
function replacedLine(row: EnvPromotionRow): string {
  const groups = new Map<string, string[]>();
  for (const move of row.moves) {
    const words = moveWords(move);
    if (words) groups.set(words, [...(groups.get(words) ?? []), move.target]);
  }
  if (groups.size <= 1) return [...groups.keys()][0] ?? "";
  return [...groups].map(([words, targets]) => `${words}: ${targets.map(targetName).join(", ")}`).join(" · ");
}

function EnvPromotionRow({ row, releaseHref }: { row: EnvPromotionRow; releaseHref: (version: string) => string }) {
  const context = [replacedLine(row), row.from && `promoted from ${row.from}`].filter(Boolean).join(" · ");
  const changed = row.note ? `${context}${context ? " · " : ""}“${row.note}”` : context;
  const partial = row.mixed;
  const rolledBack = row.rollbackTargets.map(targetName);
  const redeployed = row.moves.filter((move) => move.change === "redeploy").map((move) => targetName(move.target));
  return (
    <tr
      className="border-b border-border-subtle last:border-b-0"
      data-testid="env-promotion-row"
      data-version={row.version}
      {...(row.rollback ? { "data-rollback": "" } : {})}
    >
      <td className={TD}>
        <Link href={releaseHref(row.version)} className={cn(INK_LINK, "font-medium")} title={row.version}>
          {shortVersion(row.version)}
        </Link>
      </td>
      <td className={TD}>
        <span className="inline-flex items-center gap-1.5">
          {row.rollback && (
            <Tag tone="warning" title={`Put ${row.version} back in place of a newer release for ${rolledBack.join(", ")}`}>
              {partial ? `rollback: ${scopedLabel(rolledBack)}` : "rollback"}
            </Tag>
          )}
          {row.targets.length > 0 ? (
            <Tag title={`A scoped deploy: it moved only ${row.targets.join(", ")}`}>scoped: {scopedLabel(row.targets)}</Tag>
          ) : (
            <Tag title="A whole-release deploy: it moved every component">full</Tag>
          )}
          {row.redeploy ? (
            <Tag>redeploy</Tag>
          ) : (
            partial && redeployed.length > 0 && <Tag title={`The same release again for ${redeployed.join(", ")}`}>redeploy: {scopedLabel(redeployed)}</Tag>
          )}
        </span>
      </td>
      <td className={cn(TD, "text-ink-muted")}>
        {row.by ? `${row.by} · ` : ""}
        <Ago at={row.at} />
      </td>
      <td className={TD}>
        <ChecksMark checks={row.checks} />
      </td>
      <td className={TD}>
        <PromotionHealthMark health={row.health} bare />
      </td>
      <td className={cn(TD, "max-w-0 text-ink-muted")}>
        {changed && (
          <span className="block truncate" title={changed} data-testid="env-promotion-context">
            {context}
            {row.note && (
              <>
                {context ? " · " : ""}
                <span className="text-ink">“{row.note}”</span>
              </>
            )}
          </span>
        )}
      </td>
      <td className={TD}>
        <DigestMark row={row} />
      </td>
    </tr>
  );
}

/** sha256:3232…  →  3232323: a digest's first hex digits, git-style. */
function shortDigest(digest: string): string {
  return digest.replace(/^[a-z0-9]+:/, "").slice(0, 7);
}

/**
 * The bundle the promotion applied, else the first artifact digest it froze,
 * as a short digest; the full one, and every artifact pinned, on hover. A
 * digest is always on the row when one was recorded.
 */
function DigestMark({ row }: { row: EnvPromotionRow }) {
  const images = row.artifacts.length;
  if (!row.bundleDigest && images === 0) {
    return (
      <span className="text-ink-muted" title="No bundle or artifact digest was recorded on this promotion" data-testid="env-promotion-digest">
        —
      </span>
    );
  }
  const [first] = row.artifacts;
  const lines = [
    row.bundleDigest ? `bundle ${row.bundleDigest}` : "",
    images > 0 ? `${images} ${images === 1 ? "artifact" : "artifacts"} pinned:` : "",
    ...row.artifacts.map(([name, digest]) => `${name}: ${digest}`),
  ].filter(Boolean);
  return (
    <span className="font-mono text-code text-ink-muted" title={lines.join("\n")} data-testid="env-promotion-digest">
      {row.bundleDigest ? shortDigest(row.bundleDigest) : `${first![0]} ${shortDigest(first![1])}`}
      {!row.bundleDigest && images > 1 && <span className="font-sans"> +{images - 1}</span>}
    </span>
  );
}
