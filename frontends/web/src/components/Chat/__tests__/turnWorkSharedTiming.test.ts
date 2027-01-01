import { describe, expect, it } from "vitest";
import { formatTurnWorkElapsed, turnWorkElapsed, turnWorkTimes } from "@reliantlabs/app-core/turn-work";
import { timingFixture } from "../../../../../../packages/app-core/test/turn-work-fixture";

describe("shared work timing", () => {
  it("uses the same fixed-clock activity fixture as native", () => {
    const { startMs, endMs } = turnWorkTimes(timingFixture.parts, timingFixture.events, timingFixture.completions);
    expect(formatTurnWorkElapsed(turnWorkElapsed(startMs, endMs, false, timingFixture.now))).toBe("1:05");
    expect(formatTurnWorkElapsed(turnWorkElapsed(startMs, endMs, true, timingFixture.now))).toBe("1:40");
    expect(formatTurnWorkElapsed(turnWorkElapsed(startMs, endMs, true, startMs! - 1000))).toBe("0:00");
    expect(turnWorkElapsed(startMs, startMs! - 1, false, timingFixture.now)).toBeNull();
    expect(turnWorkTimes(timingFixture.parts, [], []).endMs).toBe(Date.parse(timingFixture.parts[1]));
  });
});
