// Copyright (c) 2025 Reliant Labs
import { create, fromJson } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import { expect, it, jest } from "@jest/globals";
import { fireEvent, render, screen } from "@testing-library/react-native";
import { ComposerWorkflowSettings } from "../src/components/composer-workflow-settings";
import { InputSchema } from "../src/gen/reliant/v1/workflow_v2_pb";

const inputs = {
  advanced: create(InputSchema, {
    type: "group",
    config: {
      case: "groupInput",
      value: {
        inputs: {
          count: { type: "number", config: { case: "numberInput", value: { default: 0, max: 2 } } },
        },
      },
    },
  }),
  active: create(InputSchema, {
    type: "boolean",
    config: { case: "booleanInput", value: { default: false } },
  }),
  text: create(InputSchema, {
    type: "string",
    config: { case: "stringInput", value: { default: "original" } },
  }),
  speed: create(InputSchema, {
    type: "enum",
    config: {
      case: "enumInput",
      value: {
        enumValues: ["slow", "fast"],
        default: fromJson(ValueSchema, "slow"),
      },
    },
  }),
};

it("renders defaults without writes and emits only explicit changes, with flat keys", async () => {
  const change = jest.fn();
  await render(
    <ComposerWorkflowSettings
      inputs={inputs}
      values={{ "advanced.count": null }}
      excludedNames={[]}
      onValueChange={change}
    />,
  );
  expect(change).not.toHaveBeenCalled();
  expect(screen.getByLabelText("advanced.count")).toHaveDisplayValue("0");
  expect(screen.getByRole("radio", { name: "active: Off" })).toBeChecked();
  expect(screen.getByRole("radio", { name: "speed: slow" })).toBeChecked();

  await fireEvent.press(screen.getByRole("radio", { name: "active: On" }));
  await fireEvent.press(screen.getByRole("radio", { name: "speed: fast" }));
  await fireEvent.changeText(screen.getByLabelText("advanced.count"), "3");
  await fireEvent.press(screen.getByRole("button", { name: "Apply advanced.count" }));
  expect(screen.getByText("Enter 2 or less.")).toBeVisible();
  expect(change).toHaveBeenCalledTimes(2);
  await fireEvent.changeText(screen.getByLabelText("advanced.count"), "0");
  await fireEvent.press(screen.getByRole("button", { name: "Apply advanced.count" }));
  await fireEvent.changeText(screen.getByLabelText("text"), "");
  await fireEvent.press(screen.getByRole("button", { name: "Apply text" }));
  await fireEvent.press(screen.getByRole("button", { name: "Clear advanced.count override" }));
  expect(change.mock.calls).toEqual([
    ["active", true],
    ["speed", "fast"],
    ["advanced.count", 0],
    ["text", ""],
    ["advanced.count", undefined],
  ]);
});

it("only permits reverting local edits, not saved values", async () => {
  const change = jest.fn();
  const view = await render(<ComposerWorkflowSettings inputs={inputs} values={{ text: "saved" }} excludedNames={[]} resettableNames={[]} onValueChange={change} />);
  expect(screen.queryByRole("button", { name: "Clear text override" })).toBeNull();
  await view.rerender(<ComposerWorkflowSettings inputs={inputs} values={{ text: "draft" }} excludedNames={[]} resettableNames={["text"]} onValueChange={change} />);
  await fireEvent.press(screen.getByRole("button", { name: "Clear text override" }));
  expect(change).toHaveBeenCalledWith("text", undefined);
});

it("makes a read-only page inert and does not render excluded controls", async () => {
  const change = jest.fn();
  await render(
    <ComposerWorkflowSettings
      inputs={inputs}
      values={{ "advanced.count": 0 }}
      excludedNames={["speed"]}
      onValueChange={change}
      disabled
    />,
  );
  expect(screen.queryByRole("radio", { name: "speed: slow" })).toBeNull();
  expect(screen.getByRole("radio", { name: "active: On" })).toBeDisabled();
  expect(screen.getByLabelText("advanced.count")).toBeDisabled();
  expect(screen.queryByRole("button", { name: "Clear advanced.count override" })).toBeNull();
  await fireEvent.press(screen.getByRole("radio", { name: "active: On" }));
  expect(change).not.toHaveBeenCalled();
});
