// Copyright (c) 2025 Reliant Labs

/**
 * The console is branded Reliant Cloud (owner, 2026-12-17): its home link,
 * the nav's brand row and the forge shell's sign-in card say so, and none
 * says "Forge", which now names only the framework and CLI. The app's own
 * shell keeps "Reliant".
 */

import { afterEach, describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";

import { AuthHeader } from "@/components/AuthLayout";
import { resetShellForTests } from "@/lib/shell";

import { ReliantCloudBrand, ReliantCloudHomeLink } from "../ReliantCloudBrand";

afterEach(() => resetShellForTests());

describe("the Reliant Cloud brand", () => {
  it("labels the console's home link for every app", () => {
    render(<ReliantCloudHomeLink href="/projects?show=apps" />);
    const link = screen.getByRole("link", { name: "Reliant Cloud: all apps" });
    expect(link).toHaveAttribute("href", "/projects?show=apps");
  });

  it("names the product beside the mark in the nav's row", () => {
    render(<ReliantCloudBrand />);
    expect(screen.getByTestId("reliant-cloud-brand")).toHaveTextContent(/^Reliant Cloud$/);
  });

  it("heads the forge shell's sign-in card Reliant Cloud, with a lockup for each mode", () => {
    resetShellForTests("forge");
    const { container } = render(<AuthHeader title="Sign in" />);
    expect(screen.getByRole("heading", { level: 1, name: "Reliant Cloud" })).toBeInTheDocument();
    expect(container).not.toHaveTextContent(/forge/i);
    const lockups = [...container.querySelectorAll("img")].map((img) => img.className);
    expect(lockups).toEqual([expect.stringContaining("dark:hidden"), expect.stringContaining("dark:block")]);
  });

  it("leaves the app's own sign-in card Reliant", () => {
    resetShellForTests("reliant");
    render(<AuthHeader title="Sign in" />);
    expect(screen.getByRole("heading", { level: 1, name: "Reliant" })).toBeInTheDocument();
    expect(screen.queryByTestId("reliant-cloud-brand")).not.toBeInTheDocument();
  });
});
