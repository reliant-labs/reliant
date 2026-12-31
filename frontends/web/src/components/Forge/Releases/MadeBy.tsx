// Copyright (c) 2026 Reliant Labs

/**
 * "Made by" on a release's commits: the Reliant chat behind each commit's pull
 * request, with its workflow, models and cost, as far as the reader may see
 * them (ChangeAttributionService). It arrives after the commits do and never
 * holds them back.
 *
 * It says what is recorded and no more. A commit without a record is "Not
 * recorded", never a person's: the record misses shell-made pull requests and
 * repositories Reliant does not follow. And where the team's work could not be
 * looked up, it says that instead.
 */

import type { DataTableColumn } from "@/components/forge-ui/data_table";
import Link from "@/components/forge-ui/link";
import Tag from "@/components/forge-ui/tag";
import { TeamContributions, type ChangeContribution } from "@/gen/reliant/v1/change_attribution_pb";
import { useChangeContributions, type ChangeContributions } from "@/hooks/change-attribution-queries";
import { chatPath } from "@/lib/paths";
import type { ReleaseCommit } from "@/services/forge/releases";

import { costWords, gitHubRepository, pullRequestOf } from "./madeByModel";
import { INK_BUTTON, INK_LINK, Note } from "./releaseParts";

/** Half of what the short columns leave: the subject beside it keeps the other half. */
export const HALF = "w-1/2 max-w-0";

/** How many chats one commit lists before "+2 more". */
const SHOWN = 3;

const TEAM_NOTE: Partial<Record<TeamContributions, string>> = {
  [TeamContributions.NOT_REQUESTED]: "Made by shows only your own chats here.",
  [TeamContributions.NO_REPOSITORY_ACCESS]:
    "Made by shows only your own chats: your GitHub account cannot access this repository through Reliant's GitHub App.",
  [TeamContributions.GITHUB_NOT_CONNECTED]:
    "Made by shows only your own chats: connect GitHub in Settings to see what your team made with Reliant.",
  [TeamContributions.CHECK_FAILED]:
    "Made by shows only your own chats: your access to this repository could not be checked with GitHub. Try again in a few minutes.",
};

/** The column, and what to say above the table; no column when nothing can be known of any of these commits. */
export function useMadeBy(repo: string, commits: readonly ReleaseCommit[]) {
  const repository = gitHubRepository(repo);
  const pullRequests = commits.flatMap((commit) => pullRequestOf(commit.subject) ?? []);
  const made = useChangeContributions(repository, pullRequests);
  if (!repository || pullRequests.length === 0 || made.unsupported) return { column: null, note: null };
  const column: DataTableColumn<ReleaseCommit & Record<string, unknown>> = {
    key: "madeBy",
    header: "Made by",
    className: `${HALF} text-ink-muted`,
    // The table keeps a cell on one line; this one wraps.
    render: (_, commit) => (
      <div className="min-w-0 whitespace-normal">
        <MadeByCell pullRequest={pullRequestOf(commit.subject)} made={made} />
      </div>
    ),
  };
  return { column, note: <MadeByNote made={made} /> };
}

function MadeByNote({ made }: { made: ChangeContributions }) {
  const teamNote = made.team === null ? undefined : TEAM_NOTE[made.team];
  if (!made.error && !teamNote) return null;
  return (
    <div className="mx-4 mb-2">
      <Note testId="release-made-by-note">
        {made.error ? (
          <>
            Who made these commits could not be read.{" "}
            <button type="button" onClick={made.retry} className={`font-medium ${INK_BUTTON}`}>
              Try again
            </button>
          </>
        ) : (
          teamNote
        )}
      </Note>
    </div>
  );
}

function MadeByCell({ pullRequest, made }: { pullRequest: number | null; made: ChangeContributions }) {
  const known = pullRequest === null ? null : made.of(pullRequest);
  if (known?.state === "loading") {
    return (
      <span data-testid="made-by-loading">
        <span className="sr-only">Loading…</span>
        <span aria-hidden="true" className="inline-block h-3 w-32 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" />
      </span>
    );
  }
  if (known?.state === "known" && known.contributions.length > 0) {
    const more = known.contributions.length - SHOWN;
    return (
      <span className="block min-w-0 space-y-1">
        {known.contributions.slice(0, SHOWN).map((contribution, i) => (
          <Contribution key={contribution.chatId ?? i} contribution={contribution} />
        ))}
        {more > 0 && <span className="block text-xs">+{more} more</span>}
      </span>
    );
  }
  if (known && !(known.state === "known" && known.complete)) {
    return <span title="Whether your team made it with Reliant could not be looked up">Unknown</span>;
  }
  return <span title="No Reliant chat is recorded for it. It may still have been made with Reliant.">Not recorded</span>;
}

function Contribution({ contribution }: { contribution: ChangeContribution }) {
  const { chatId, workflow, models, cost, unconfirmed } = contribution;
  const spent = cost ? costWords(cost) : null;
  const more = models.length > 1 ? ` +${models.length - 1}` : "";
  return (
    <span className="block" data-testid="made-by">
      {chatId ? (
        <Link href={chatPath(chatId)} className={INK_LINK} title="Open your chat">
          Reliant
        </Link>
      ) : (
        <span className="text-ink">Reliant</span>
      )}
      {workflow && ` · ${workflow} workflow`}
      {(models.length > 0 || spent) && " · "}
      {/* What it ran on and cost keep together: they are the second line when one is too short. */}
      <span className="inline-block">
        {models.length > 0 && <span title={models.join(", ")}>{`${models[0]}${more}`}</span>}
        {models.length > 0 && spent && " · "}
        {spent && (
          <span title={spent.detail} className="tabular-nums">
            {spent.text}
          </span>
        )}
      </span>
      {unconfirmed && (
        <>
          {" "}
          <Tag title="GitHub's record of this pull request does not confirm that you opened it, so your team does not see this.">only you see this</Tag>
        </>
      )}
    </span>
  );
}
