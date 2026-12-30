// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ChatTracePartialReason, ChatTraceTotalsSchema } from "@/gen/reliant/v1/chat_trace_pb";

import { callCostLabel, partialReasonText, totalCostLines } from "../chatTraceView";

describe("callCostLabel", () => {
  it("labels each basis, and never shows an unknown cost as $0", () => {
    expect(callCostLabel({ costUsdNanos: 1_230_000_000n, costBasis: "reported" }).text).toBe("$1.23");
    expect(callCostLabel({ costUsdNanos: 5_000_000n, costBasis: "estimated" }).text).toBe("$0.0050 est.");
    expect(callCostLabel({ costUsdNanos: undefined, costBasis: "unpriced" }).text).toBe("unpriced");
    expect(callCostLabel({ costUsdNanos: undefined, costBasis: "" })).toMatchObject({ text: "cost unknown", priced: false });
    expect(callCostLabel({ costUsdNanos: undefined, costBasis: "reported" }).text).toBe("cost unknown");
  });

  it("shows a recorded cost with no recorded basis, and says the basis is missing", () => {
    const label = callCostLabel({ costUsdNanos: 10_000_000n, costBasis: "" });
    expect(label.text).toBe("$0.0100");
    expect(label.title).toMatch(/not recorded/);
  });
});

describe("totalCostLines", () => {
  it("keeps reported and estimated apart, each with its call count", () => {
    const lines = totalCostLines(
      create(ChatTraceTotalsSchema, {
        reportedCostUsdNanos: 2_000_000_000n,
        reportedCalls: 3n,
        estimatedCostUsdNanos: 500_000_000n,
        estimatedCalls: 2n,
      }),
    );
    expect(lines).toEqual([
      { key: "reported", label: "Reported", amount: "$2.00", calls: 3 },
      { key: "estimated", label: "Estimated", amount: "$0.5000 est.", calls: 2 },
    ]);
  });

  it("has no line, not a $0 line, when nothing was recorded", () => {
    expect(totalCostLines(create(ChatTraceTotalsSchema, {}))).toEqual([]);
  });
});

describe("partialReasonText", () => {
  it("says something for a reason this build does not know", () => {
    expect(partialReasonText(99 as ChatTracePartialReason)).toBe("Part of this trace is missing.");
    expect(partialReasonText(ChatTracePartialReason.SPANS_MISSING)).toMatch(/not exported or not kept/);
    expect(partialReasonText(ChatTracePartialReason.SPANS_UNAVAILABLE)).toBe("Steps could not be read. Model calls are still listed.");
  });
});
