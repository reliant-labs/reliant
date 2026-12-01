// Copyright (c) 2026 Reliant Labs

/**
 * THE PUBLIC DEMO's tour: Reliant as one product, on the shop world's one
 * story (fixtures/shop/shopStory.ts, workspace.ts). Registered by the demo
 * layer alone (install.ts); everywhere else `demo` is the registry's
 * DEMO_ELSEWHERE, never available, so the signed-in app has no such tour and
 * never links How it was built.
 *
 * The story, in fourteen stops, each on a real page of the shell:
 *
 *   agents      a chat at work (its question), what waits for your approval,
 *               the workflows that run by themselves, the Inbox
 *   the app     shop's console: what each environment runs, then the
 *               incident: v1.8.3 in prod fails one order in eight
 *               (OrdersErrorRateHigh), the failed request's trace and its
 *               logs, handing the alert to an agent
 *   the fix     Releases (roll back to v1.8.2, or promote v1.8.4 from dev),
 *               the flaky test that saw it coming, security and data
 *   the end     How it was built (DEMO_BUILT_PATH): the recorded forge run
 *               that wrote shop, and the sign-up
 *
 * Every step moves on with Next: there is no required action, so a visitor
 * on a phone, or one who clicks elsewhere, is never stuck. Each step's route
 * opens its page with the story's scope (prod, the failed request), so Back
 * and a reload land where the step expects.
 *
 * It supersedes the app's two journeys here (Journey.supersedes): they leave
 * the picker, and an old `?tour=forge:<step>` or `?tour=workflows:<step>`
 * link opens this tour at the stop covering the same ground (ALIASES). On a
 * phone its steps are the shell's bottom sheet (Journey.phoneSheet), and the
 * phone stays on the shell while it runs. Finish and Exit tour leave the
 * visitor where they are (Journey.closeInPlace): every page is theirs to
 * keep exploring.
 */

import { ArrowUpRight } from "lucide-react";

import { DEMO_TRACE_ID } from "@/components/Onboarding/journeys/forge";
import type { Journey, JourneyRoute } from "@/components/Onboarding/types";
import { DEFAULT_ENV } from "@/components/Forge/Console/envScope";
import { consolePath, type ConsoleTarget } from "@/components/Forge/Console/paths";
import { FIXTURE_APP } from "@/components/Forge/Sample/sampleApp";
import { DEMO_BUILT_PATH, demoLayer } from "@/lib/demoLayer";
import { chatPath, inboxPath, workflowLibraryPath } from "@/lib/paths";

import { signupHref, trackSignupClick } from "./signup";

/** The chat the tour opens: the agent fixing bundle discounts (fixtures/shop/workspace.ts CHAT_IDS.cartTotals). */
export const TOUR_CHAT_ID = "shop-chat-cart-totals";
/** In the failed CreateOrder trace (DEMO_TRACE_ID): api's payments.Charge, two calls to the provider, 2.98s of 3s. */
export const TOUR_PAYMENT_SPAN_ID = "b3";
/** The alert the incident fires (fixtures/shop: DEMO_INCIDENT). */
export const TOUR_ALERT = "OrdersErrorRateHigh";
/** The flaky test the incident's timeout shows up in. */
export const TOUR_FLAKY_TEST = "TestCreateOrder_RetryOnTimeout";

// The panel keys a console step clears, so arriving (Back included) starts from the page, not an open item.
const CLOSED = { trace: undefined, span: undefined, issue: undefined };

const OPEN_LABEL = "Open the page";
const OPEN_MESSAGE = "This stop of the tour is on another page.";

/** A step on a page of the app's shell. */
function page(path: string, search: Record<string, unknown> = {}): JourneyRoute {
  return { path, open: { to: path, search }, label: OPEN_LABEL, message: OPEN_MESSAGE };
}

/**
 * A step on one of shop's console pages, in prod (the story's environment):
 * named on every step, because the console remembers the scope a page was
 * last opened in (Forge/Console/envScope.ts).
 */
function consoleStop(target: ConsoleTarget, search: Record<string, unknown> = {}, path?: string): JourneyRoute {
  const to = consolePath(FIXTURE_APP, target);
  return { path: path ?? to, open: { to, search: { ...CLOSED, env: DEFAULT_ENV, ...search } }, label: OPEN_LABEL, message: OPEN_MESSAGE };
}

const observability = consolePath(FIXTURE_APP, { kind: "obs-overview" });

function TourEnd() {
  return (
    <>
      <p>
        shop was built by an agent with forge, Reliant&apos;s framework. The agent wrote its API and logic; forge generated the rest, from
        the database to the deploys and monitoring you just walked through. Press play to watch the recorded run.
      </p>
      <div className="mt-3 flex flex-wrap items-center gap-3">
        <a
          href={signupHref("tour")}
          target="_blank"
          rel="noopener"
          onClick={() => trackSignupClick("tour")}
          className="no-color inline-flex min-h-8 items-center gap-1.5 rounded-md bg-primary px-3 text-ui font-medium text-primary-foreground hover:bg-primary/90 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring max-sm:min-h-11"
          data-testid="demo-tour-signup"
        >
          Sign up free
          <ArrowUpRight className="size-3.5" aria-hidden="true" />
        </a>
        <span className="text-meta text-muted-foreground">Or keep exploring: every page here is yours to click.</span>
      </div>
    </>
  );
}

/**
 * The app's journeys' steps, by the stop of this tour that covers the same
 * ground: an old link (a bookmark, the landing page, a forge demo URL) opens
 * there. A step not listed opens the tour's first stop.
 */
export const DEMO_TOUR_ALIASES: Readonly<Record<string, string>> = {
  "fg-intro": "dm-overview",
  "fg-console": "dm-overview",
  "fg-nav": "dm-overview",
  "fg-instrumented": "dm-overview",
  "fg-analytics": "dm-overview",
  "fg-deployments": "dm-releases",
  "fg-trace": "dm-trace",
  "fg-hops": "dm-trace",
  "fg-inside": "dm-trace",
  "fg-profile": "dm-trace",
  "fg-graph": "dm-trace",
  "fg-logs": "dm-logs",
  "fg-issue": "dm-incident",
  "fg-oncall": "dm-ask",
  "fg-agent": "dm-ask",
  "fg-ask": "dm-ask",
  "fg-tests": "dm-tests",
  "fg-data": "dm-guardrails",
  "fg-security": "dm-guardrails",
  "fg-configure": "dm-guardrails",
  "fg-built": "dm-built",
  "fg-done": "dm-built",
  "wf-example": "dm-workflows",
  "wf-edge": "dm-workflows",
  "wf-loop": "dm-workflows",
  "wf-branch": "dm-workflows",
  "wf-trigger": "dm-workflows",
  "wf-machine": "dm-workflows",
  "wf-inputs": "dm-workflows",
  "wf-outro-layout": "dm-chat",
};

export const demoJourney: Journey = {
  id: "demo",
  version: 1,
  // Nothing re-offers it: every visit is a first one, and the tour starts only when the visitor asks.
  reshowAfterVersionBump: false,
  title: "Take the tour",
  description: "Reliant end to end on a sample app: agents at work, an incident in prod, and the fix.",
  controls: "callout",
  isAvailable: () => demoLayer() !== null,
  supersedes: ["forge", "workflows"],
  aliases: DEMO_TOUR_ALIASES,
  phoneSheet: true,
  closeInPlace: true,
  steps: [
    {
      id: "dm-intro",
      title: "Meet shop",
      description:
        "This is Reliant, signed in as the team behind shop, a small online store. Agents write and ship its code, and Reliant runs it. Here is their last hour, including the release that broke checkout.",
      get route() {
        return page(chatPath(TOUR_CHAT_ID));
      },
    },
    {
      id: "dm-chat",
      title: "Agents work in chats",
      description:
        "Each chat is an agent at work in shop's code, on a cloud machine. This one is fixing bundle discounts, and has started two more agents to review and test the change.",
      // The chat's header: its threads (the agents it started) and runs. The transcript scrolls, and a card
      // in it may not be drawn yet; the header always is.
      target: "[data-testid='chat-top-bar']",
      get route() {
        return page(chatPath(TOUR_CHAT_ID));
      },
    },
    {
      id: "dm-approval",
      title: "You approve what matters",
      description: "Now it wants to push. Anything you haven't allowed waits here for a yes, so nothing ships that you didn't see.",
      target: "[data-testid='permissions-panel']",
      tooltipPosition: "top",
      get route() {
        return page(chatPath(TOUR_CHAT_ID));
      },
    },
    {
      id: "dm-workflows",
      title: "Workflows run themselves",
      description:
        "A workflow is a process your agents repeat: implement, review, verify. Put one on a schedule or an event and it runs on its own. Nightly CI triage has failed twice, so it is flagged for you.",
      target: "[data-testid='on-summary']",
      get route() {
        return page(workflowLibraryPath());
      },
    },
    {
      id: "dm-inbox",
      title: "One inbox for everything",
      description:
        "Approvals, agents' questions and broken automations, from every chat, wait here. Leave your agents running: you will know the moment they need you.",
      target: "[data-tour='inbox-list']",
      get route() {
        return page(inboxPath());
      },
    },
    {
      id: "dm-overview",
      title: "The app, live",
      description:
        "Reliant also runs what your agents build. This is shop's console: what each environment runs, its traffic, errors and latency. prod runs v1.8.3, shipped within the hour; v1.8.4 is in dev.",
      target: "[data-testid='overview-env-strip']",
      get route() {
        return consoleStop({ kind: "overview" });
      },
    },
    {
      id: "dm-incident",
      title: "Then something broke",
      description:
        "Since v1.8.3 reached prod, one order in eight fails, and an alert is firing. Reliant ties it to the release that caused it, and offers the way back.",
      target: "[data-testid='overview-card-attention']",
      get route() {
        return consoleStop({ kind: "overview" });
      },
    },
    {
      id: "dm-trace",
      title: "Follow one failed order",
      description:
        "Every request is traced across services, with no setup. In this failed order, the payment call took 2.98 of its 3 seconds: v1.8.3 retries a slow payment provider.",
      target: `[data-testid='trace-span-row'][data-span-id='${TOUR_PAYMENT_SPAN_ID}']`,
      get route() {
        return consoleStop({ kind: "obs-view", view: "traces" }, { trace: DEMO_TRACE_ID }, observability);
      },
    },
    {
      id: "dm-logs",
      title: "Exactly what it logged",
      description: "Each log line carries its request's trace, so this is everything that one order logged, across three services. No query to write.",
      target: "[data-testid='obs-logs-table']",
      get route() {
        return consoleStop({ kind: "obs-view", view: "logs" }, { trace: DEMO_TRACE_ID }, observability);
      },
    },
    {
      id: "dm-ask",
      title: "Hand it to an agent",
      description:
        "The alert names what crossed the line: 12% of orders failing. Ask Reliant opens a chat with it, its traces and the suspect release attached. Or let a workflow pick up every new alert by itself.",
      // The whole alert, its Ask Reliant button included: the card goes below it, not over its text.
      target: `[data-testid='obs-alert-${TOUR_ALERT}']`,
      get route() {
        return consoleStop({ kind: "obs-view", view: "alerts" }, {}, observability);
      },
    },
    {
      id: "dm-releases",
      title: "Roll back, or ship the fix",
      description:
        "Each release is built once and promoted as is, so prod can go back to v1.8.2 in a click. Better: v1.8.4, maya's fix, already runs in dev and is ready to promote.",
      target: "[data-testid='releases-pipeline']",
      get route() {
        return consoleStop({ kind: "releases" });
      },
    },
    {
      id: "dm-tests",
      title: "The test that saw it coming",
      description: `${TOUR_FLAKY_TEST} failed, then passed on retry, in a third of its runs: the same timeout. Reliant keeps every run, commit by commit, so a flaky test gets fixed instead of retried.`,
      target: `[data-testid='tests-flake-row-${TOUR_FLAKY_TEST}']`,
      get route() {
        return consoleStop({ kind: "tests-flaky" });
      },
    },
    {
      id: "dm-guardrails",
      title: "Security and data, built in",
      description:
        "Every release lists what it ships and is scanned for known vulnerabilities; an agent can patch one on its own branch. Under Data, reading prod's database asks for a reason, and every read is recorded.",
      target: "[data-testid='vuln-list']",
      get route() {
        return consoleStop({ kind: "vulnerabilities" });
      },
    },
    {
      id: "dm-built",
      title: "Built by an agent, with forge",
      description: <TourEnd />,
      target: "[data-testid='scaffold-replay']",
      get route() {
        return page(DEMO_BUILT_PATH);
      },
    },
  ],
};

