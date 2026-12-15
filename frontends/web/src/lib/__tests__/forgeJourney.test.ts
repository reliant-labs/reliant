import { describe, expect, it } from "vitest";
import { FORGE_JOURNEY_SESSION_KEY, FORGE_TOUR_STORAGE_KEY, forgeJourneyEntry, forgeTourInProgress, isClaimEntry } from "@/lib/forgeJourney";
import { getTourShell, setTourShell } from "@/components/Onboarding/tourShell";

const store = (initial: Record<string, string> = {}) => {
  const data = new Map(Object.entries(initial));
  return {
    data,
    getItem: (k: string) => data.get(k) ?? null,
    setItem: (k: string, v: string) => void data.set(k, v),
    removeItem: (k: string) => void data.delete(k),
  };
};

const entry = (over: Partial<Parameters<typeof forgeJourneyEntry>[0]> = {}) =>
  forgeJourneyEntry({ search: "", pathname: "/", heldJourney: undefined, session: store(), local: store(), ...over });

describe("forgeJourneyEntry", () => {
  it("names what chose the journey, in order: the param, a claim, the held journey, the tab, a tour", () => {
    const tour = store({ [FORGE_TOUR_STORAGE_KEY]: JSON.stringify({ "onboarding.journey": "forge" }) });
    expect(entry({ search: "?journey=forge", pathname: "/claim", heldJourney: "forge", local: tour })).toBe("journey_param");
    expect(entry({ pathname: "/claim", heldJourney: "forge", local: tour })).toBe("claim");
    expect(entry({ heldJourney: "forge", local: tour })).toBe("held_journey");
    expect(entry({ session: store({ [FORGE_JOURNEY_SESSION_KEY]: "1" }), local: tour })).toBe("session");
    expect(entry({ local: tour })).toBe("tour");
    expect(entry()).toBe("none");
  });

  it("does not record a tour or a held journey beyond the tab's own entry", () => {
    const session = store();
    expect(entry({ session, local: store({ [FORGE_TOUR_STORAGE_KEY]: JSON.stringify({ "onboarding.journey": "forge" }) }) })).toBe("tour");
    expect(session.data.size).toBe(0);
  });

  it("recognises a claim entry only on /claim itself", () => {
    expect(isClaimEntry("/claim")).toBe(true);
    expect(isClaimEntry("/claim/")).toBe(true);
    expect(isClaimEntry("/claimx")).toBe(false);
    expect(isClaimEntry("/o/acme/claim")).toBe(false);
  });

  it("works with no storage at all", () => {
    expect(entry({ session: null, local: null })).toBe("none");
    expect(entry({ session: null, local: null, pathname: "/claim" })).toBe("claim");
  });
});

describe("forgeTourInProgress", () => {
  it("counts a started, unfinished forge tour only", () => {
    expect(forgeTourInProgress(JSON.stringify({ "onboarding.completed_steps": JSON.stringify(["forge:welcome"]) }))).toBe(true);
    expect(forgeTourInProgress(JSON.stringify({ "onboarding.skipped_steps": JSON.stringify(["forge:welcome"]) }))).toBe(true);
    expect(forgeTourInProgress(JSON.stringify({ "onboarding.journey_resume": "forge:x" }))).toBe(true);
    expect(forgeTourInProgress(JSON.stringify({ "onboarding.journey": "workflows" }))).toBe(false);
    expect(forgeTourInProgress(JSON.stringify({ "onboarding.journey": "forge", "onboarding.tour.forge.v1.completed": "skipped" }))).toBe(false);
    expect(forgeTourInProgress(JSON.stringify({ "onboarding.journey": "forge", "onboarding.tour.forge.v3.completed": "shown" }))).toBe(true);
    expect(forgeTourInProgress("{}")).toBe(false);
    expect(forgeTourInProgress("[]")).toBe(false);
    expect(forgeTourInProgress(null)).toBe(false);
  });
});

describe("tourShell", () => {
  it("no longer reads the hostname: Reliant until a boot says otherwise", () => {
    setTourShell(null);
    // jsdom's host is localhost; the point is the module has no host fallback left.
    expect(getTourShell()).toBe("reliant");
    setTourShell("forge");
    expect(getTourShell()).toBe("forge");
    setTourShell(null);
  });
});
