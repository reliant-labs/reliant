/**
 * Every intentional difference between the web and native transcripts, in one
 * place. The grouping and visibility rules are the same code; a client only
 * differs by what it can draw or act on, and by what it may show.
 */
import type { SurfacedToolPolicy } from "./surfaced-tools";

export interface TranscriptPolicy {
  /** `omitted`: the client draws no "Thought" rows, so reasoning counts as blank. */
  thinking: "row" | "omitted";
  /**
   * Rows between messages (thread dividers, errors, info, run outputs). A fold
   * splits at one only where it is drawn: splitting at an invisible row would
   * show two folds with nothing between them.
   */
  inlineEvents: boolean;
  /** Adjacent surfaced calls of one message share a row. */
  joinSurfacedCalls: boolean;
  /** Whether work folds are drawn at all. */
  folds: boolean;
  /**
   * A thread nothing the client holds describes: left out (it may be a
   * sub-agent's), or kept as an ordinary thread.
   */
  unclassifiedThreads: "omit" | "keep";
  /**
   * A fold that opens on a lone agent report keeps that row's key, so the row
   * is not remounted when a second report or a tool call makes it a fold.
   */
  loneReportKeepsKey: boolean;
  /** A fold's "Coordinating" headline counts the child runs it started, not its spawn calls. */
  childRunsInHeadline: boolean;
  surfaced: SurfacedToolPolicy;
}

export const WEB_TRANSCRIPT_POLICY: TranscriptPolicy = {
  thinking: "row",
  inlineEvents: true,
  joinSurfacedCalls: true,
  folds: true,
  // Web reads the execution tree, which names every real thread.
  unclassifiedThreads: "omit",
  // Web has always named such a fold `work-<id>`.
  loneReportKeepsKey: false,
  childRunsInHeadline: false,
  surfaced: {
    question: true,
    machine: true,
    wait: true,
    approval: true,
    media: true,
    spawn: true,
    automation: true,
    deploy: true,
    // The web cards read what they show and say how it ended.
    dropRefused: false,
  },
};

/**
 * Native.
 *
 * `ownerDetails`: this person may read tool arguments. A shared viewer, a
 * reply participant or an unverified chat may not, and gets no row built from
 * a question's text.
 *
 * `viewer`: a shared chat, where no work fold is drawn.
 */
export function mobileTranscriptPolicy({ ownerDetails, viewer }: { ownerDetails: boolean; viewer: boolean }): TranscriptPolicy {
  return {
    // No native thought row.
    thinking: "omitted",
    // No native divider, error, info or run-output rows. The latest run error
    // is above the composer.
    inlineEvents: false,
    // Each native row shows one call.
    joinSurfacedCalls: false,
    folds: !viewer,
    // Native has no execution tree: an unknown thread may be inherited
    // history, which must not disappear.
    unclassifiedThreads: "keep",
    // Native rows hold what is open, and the list restores its position by key.
    loneReportKeepsKey: true,
    childRunsInHeadline: true,
    surfaced: {
      question: ownerDetails,
      wait: true,
      spawn: true,
      // Every pending approval is listed above the composer.
      approval: false,
      // No native connect-a-machine or create-automation action: the row says
      // to do it in the web app, so it is not lost inside a fold.
      machine: ownerDetails,
      automation: ownerDetails,
      // No native media or deployed-app card yet, and nothing to act on: the
      // call stays in its fold.
      media: false,
      deploy: false,
      // A native wait row is joined to its wait by call id, and a native
      // machine row is a sentence: neither can show how a refused call ended.
      dropRefused: true,
    },
  };
}
