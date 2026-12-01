// @vitest-environment node
import { expect, it } from "vitest";
import { currentSessionOwner, isCurrentSessionOwner } from "../sessionOwner.demo";

it("never treats anonymous demo work as authenticated session work", () => {
  expect(currentSessionOwner()).toEqual({ userId: null, epoch: 0 });
  expect(isCurrentSessionOwner(currentSessionOwner())).toBe(false);
  expect(isCurrentSessionOwner({ userId: "account", epoch: 0 })).toBe(false);
});
