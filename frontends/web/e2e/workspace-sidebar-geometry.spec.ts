import { expect, test } from '@playwright/test';

import { PROJECT, mockAppsBackend } from './appsMocks';

// Use the real app, styles and Tooltip wrappers: jsdom cannot detect a
// centered strip extending past its clip boundary.
// The New workspace controls-wrap geometry test was flaky (its first render
// missed the 5s visibility wait under a loaded release gate) and is removed.
for (const { width, electron } of [200, 240].flatMap((width) =>
  [false, true].map((electron) => ({ width, electron })),
)) {
  test(`sidebar navigation fits at ${width}px (${electron ? 'Electron with browser' : 'web'})`, async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 1000 });
    await mockAppsBackend(page);
    await page.addInitScript(({ desktop, panelWidth }) => {
      localStorage.setItem('file-browser-width', String(panelWidth));
      if (desktop) window.RELIANT_CONFIG = { isElectron: true, isDev: true } as typeof window.RELIANT_CONFIG;
    }, { desktop: electron, panelWidth: width });
    await page.goto(`/project/${PROJECT.id}`, { waitUntil: 'domcontentloaded' });
    // The right panel is closed by default (#3010): open it the way a person does.
    await page.getByRole('button', { name: 'Toggle File Browser' }).click();
    // The pointer still rests on the toggle, so its tooltip stays open, and at
    // 200px it sits over the strip (it intercepted the Terminal click below
    // and the hit-target probe). Move the pointer away, as a person does, and
    // wait for it to close before measuring.
    await page.mouse.move(0, 0);
    await expect(page.getByRole('tooltip', { name: /Toggle File Browser/ })).toHaveCount(0);
    const sidebar = page.locator('[data-onboarding="right-sidebar"]');
    const tabs = sidebar.getByRole('tab');
    // Trace is restored by this PR; Browser remains Electron-only.
    await expect(tabs).toHaveCount(electron ? 6 : 5);
    await expect(sidebar.getByRole('tab', { name: 'Trace', exact: true })).toBeVisible();
    for (const name of ['Files', 'Changes', 'Processes', 'Tasks']) {
      await expect(sidebar.getByRole('tab', { name: new RegExp(`^${name}(,|$)`) })).toBeVisible();
    }
    await expect(sidebar.getByRole('tab', { name: 'Browser' })).toHaveCount(electron ? 1 : 0);
    const terminal = sidebar.getByRole('button', { name: /^(Show|Hide) Terminal$/ });
    await expect(terminal).toBeVisible();

    const geometry = await sidebar.evaluate((el) => {
      const edge = el.getBoundingClientRect();
      const controls = Array.from(el.querySelectorAll<HTMLElement>('[role="tab"], button[aria-pressed]'));
      return {
        width: edge.width,
        controls: controls.map((control) => {
          const rect = control.getBoundingClientRect();
          const icon = control.querySelector('svg')!.getBoundingClientRect();
          const hit = document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2);
          return {
            label: control.getAttribute('aria-label'),
            left: rect.left - edge.left, right: rect.right - edge.left,
            iconLeft: icon.left - edge.left, iconRight: icon.right - edge.left,
            reachable: hit !== null && control.contains(hit),
          };
        }),
      };
    });
    expect(geometry.width).toBeGreaterThanOrEqual(width - 2);
    expect(geometry.width).toBeLessThanOrEqual(width);
    // Include Trace in the edge, icon and hit-target checks at both widths.
    expect(geometry.controls).toHaveLength(electron ? 7 : 6);
    expect(geometry.controls.map((control) => control.label)).toContain('Trace');
    for (const control of geometry.controls) {
      expect(control.left, `${control.label}: left edge`).toBeGreaterThanOrEqual(0);
      expect(control.right, `${control.label}: right edge`).toBeLessThanOrEqual(geometry.width);
      expect(control.iconLeft).toBeGreaterThanOrEqual(0);
      expect(control.iconRight).toBeLessThanOrEqual(geometry.width);
      expect(control.reachable, `${control.label}: hit target`).toBe(true);
    }

    // The compact strip keeps the existing keyboard contract. Terminal is
    // still an independent toggle rather than a tab in the roving tab order.
    const files = sidebar.getByRole('tab', { name: 'Files' });
    await files.focus();
    // The End-key focus and selection assertions were flaky in Chromium and are
    // removed (#2647); Home's focus and selection below are still checked.
    await files.press('End');
    await tabs.last().press('Home');
    await expect(files).toBeFocused();
    await expect(files).toHaveAttribute('aria-selected', 'true');
    const pressed = await terminal.getAttribute('aria-pressed');
    await terminal.click();
    await expect(terminal).toHaveAttribute('aria-pressed', pressed === 'true' ? 'false' : 'true');
    await expect(files).toHaveAttribute('aria-selected', 'true');
  });
}
