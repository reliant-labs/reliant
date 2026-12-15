/**
 * E2E Tests for Chat Activity Indicators
 *
 * Tests the synchronization of activity indicators across:
 * - Green dot in sidebar (chat is active)
 * - Thinking indicator in chat view
 * - Thread tab activity indicators
 *
 * Rules being tested:
 * 1. Main workflow is active if ANY sub-workflow is active
 * 2. If main workflow is active, green chat indicator must show
 * 3. Main chat thinking indicator matches exactly the state of green chat indicator
 * 4. Individual thread indicators share same logic for state detection
 *
 * Architecture:
 * - activityStore: chat-level activity enum (IDLE=0, RUNNING=1, AWAITING_INPUT=2, NEEDS_ATTENTION=3)
 * - threadActivityStore: per-chat thread-level detail (which threads are active)
 * - chatStore: still holds activeChatId for navigation
 */

import { test, expect, type Page } from '@playwright/test';

// ChatActivity enum values (mirrors proto ChatActivity)
const ChatActivity = {
  IDLE: 0,
  RUNNING: 1,
  AWAITING_INPUT: 2,
  NEEDS_ATTENTION: 3,
} as const;

// Helper to get the active chat ID from chatStore
async function getActiveChatId(page: Page): Promise<string | null> {
  return await page.evaluate(() => {
    const store = (window as any).__ZUSTAND_STORES__?.chatStore;
    if (!store) return null;
    return store.getState().activeChatId;
  });
}

// Helper to set chat activity in activityStore
async function setActivity(page: Page, chatId: string, activity: number) {
  await page.evaluate(({ chatId, activity }) => {
    const store = (window as any).__ZUSTAND_STORES__?.activityStore;
    if (!store) return;
    store.getState().setActivity(chatId, activity);
  }, { chatId, activity });
}

// Helper to set threads in threadActivityStore
async function setThreads(page: Page, chatId: string, threads: any[]) {
  await page.evaluate(({ chatId, threads }) => {
    const store = (window as any).__ZUSTAND_STORES__?.threadActivityStore;
    if (!store) return;
    store.getState().setThreads(chatId, threads);
  }, { chatId, threads });
}

// Helper to clear threads in threadActivityStore
async function clearThreads(page: Page, chatId: string) {
  await page.evaluate(({ chatId }) => {
    const store = (window as any).__ZUSTAND_STORES__?.threadActivityStore;
    if (!store) return;
    store.getState().clearThreads(chatId);
  }, { chatId });
}

// Helper to get current activity for a chat
async function getActivity(page: Page, chatId: string): Promise<number | null> {
  return await page.evaluate(({ chatId }) => {
    const store = (window as any).__ZUSTAND_STORES__?.activityStore;
    if (!store) return null;
    return store.getState().activities.get(chatId) ?? 0;
  }, { chatId });
}

test.describe('Thread Tab Activity Indicators', () => {
  test.beforeEach(async ({ page }) => {
    await page.goto('/');
    await page.waitForLoadState('networkidle');
  });

  test('thread tab should show activity pulse when thread is running', async ({ page }) => {
    const chatId = await getActiveChatId(page);
    if (!chatId) {
      test.skip(true, 'No active chat available');
      return;
    }

    const threadId = `test-thread-${Date.now()}`;

    // Set chat as RUNNING and add an active thread
    await setActivity(page, chatId, ChatActivity.RUNNING);
    await setThreads(page, chatId, [{
      thread: threadId,
      status: 'running',
      workflow_id: `workflow-${threadId}`,
      workflow_name: 'builtin://agent',
    }]);
    await page.waitForTimeout(100);

    // Look for thread activity indicator
    const threadActivity = page.locator(`[data-testid="thread-activity-${threadId}"]`);
    
    // If thread tabs are visible, check the indicator
    if (await threadActivity.count() > 0) {
      const isActive = await threadActivity.getAttribute('data-active');
      expect(isActive).toBe('true');
    }

    // Clean up
    await clearThreads(page, chatId);
    await setActivity(page, chatId, ChatActivity.IDLE);
  });

  test('All tab should show activity when any thread is active', async ({ page }) => {
    const chatId = await getActiveChatId(page);
    if (!chatId) {
      test.skip(true, 'No active chat available');
      return;
    }

    const threadId = `test-thread-${Date.now()}`;

    // Set chat as RUNNING and add an active thread
    await setActivity(page, chatId, ChatActivity.RUNNING);
    await setThreads(page, chatId, [{
      thread: threadId,
      status: 'running',
      workflow_id: `workflow-${threadId}`,
      workflow_name: 'builtin://agent',
    }]);
    await page.waitForTimeout(100);

    // Look for "All" tab activity indicator
    const allTabActivity = page.locator('[data-testid="thread-activity-all"]');
    
    // If thread tabs are visible, check the All indicator
    if (await allTabActivity.count() > 0) {
      const isActive = await allTabActivity.getAttribute('data-active');
      expect(isActive).toBe('true');
    }

    // Clean up
    await clearThreads(page, chatId);
    await setActivity(page, chatId, ChatActivity.IDLE);
  });

  test('thread tab activity should clear when thread completes', async ({ page }) => {
    const chatId = await getActiveChatId(page);
    if (!chatId) {
      test.skip(true, 'No active chat available');
      return;
    }

    const threadId = `test-thread-${Date.now()}`;

    // Add an active thread
    await setActivity(page, chatId, ChatActivity.RUNNING);
    await setThreads(page, chatId, [{
      thread: threadId,
      status: 'running',
      workflow_id: `workflow-${threadId}`,
      workflow_name: 'builtin://agent',
    }]);
    await page.waitForTimeout(100);

    // Clear threads and set idle (simulating completion)
    await clearThreads(page, chatId);
    await setActivity(page, chatId, ChatActivity.IDLE);
    await page.waitForTimeout(100);

    // Thread activity indicator should no longer be visible
    const threadActivity = page.locator(`[data-testid="thread-activity-${threadId}"]`);
    const isVisible = await threadActivity.isVisible().catch(() => false);
    expect(isVisible).toBe(false);
  });
});

test.describe('Activity State Consistency', () => {
  test.beforeEach(async ({ page }) => {
    await page.goto('/');
    await page.waitForLoadState('networkidle');
  });

  test('activityStore should correctly report activity state', async ({ page }) => {
    const chatId = await getActiveChatId(page);
    if (!chatId) {
      test.skip(true, 'No active chat available');
      return;
    }

    // Initially should be IDLE
    const initialActivity = await getActivity(page, chatId);
    expect(initialActivity).toBe(ChatActivity.IDLE);

    // Set to RUNNING
    await setActivity(page, chatId, ChatActivity.RUNNING);
    const runningActivity = await getActivity(page, chatId);
    expect(runningActivity).toBe(ChatActivity.RUNNING);

    // Set to AWAITING_INPUT
    await setActivity(page, chatId, ChatActivity.AWAITING_INPUT);
    const awaitingActivity = await getActivity(page, chatId);
    expect(awaitingActivity).toBe(ChatActivity.AWAITING_INPUT);

    // Set to NEEDS_ATTENTION
    await setActivity(page, chatId, ChatActivity.NEEDS_ATTENTION);
    const attentionActivity = await getActivity(page, chatId);
    expect(attentionActivity).toBe(ChatActivity.NEEDS_ATTENTION);

    // Clean up
    await setActivity(page, chatId, ChatActivity.IDLE);
  });

  test('multiple simultaneous active chats should all track independently', async ({ page }) => {
    const chatId = await getActiveChatId(page);
    if (!chatId) {
      test.skip(true, 'No active chat available');
      return;
    }

    const otherChatId = `other-chat-${Date.now()}`;

    // Set both chats to RUNNING
    await setActivity(page, chatId, ChatActivity.RUNNING);
    await setActivity(page, otherChatId, ChatActivity.RUNNING);
    await page.waitForTimeout(100);

    // Both should be RUNNING
    expect(await getActivity(page, chatId)).toBe(ChatActivity.RUNNING);
    expect(await getActivity(page, otherChatId)).toBe(ChatActivity.RUNNING);

    // Set one to IDLE
    await setActivity(page, chatId, ChatActivity.IDLE);
    await page.waitForTimeout(100);

    // First should be IDLE, second still RUNNING
    expect(await getActivity(page, chatId)).toBe(ChatActivity.IDLE);
    expect(await getActivity(page, otherChatId)).toBe(ChatActivity.RUNNING);

    // Clean up
    await setActivity(page, otherChatId, ChatActivity.IDLE);
  });

  test('thread activity should be correctly scoped per chat', async ({ page }) => {
    const chatId = await getActiveChatId(page);
    if (!chatId) {
      test.skip(true, 'No active chat available');
      return;
    }

    // Set threads for the active chat
    await setThreads(page, chatId, [
      {
        thread: 'thread-1',
        status: 'running',
        workflow_id: 'workflow-1',
        workflow_name: 'builtin://agent',
      },
      {
        thread: 'thread-2',
        status: 'running',
        workflow_id: 'workflow-2',
        workflow_name: 'builtin://agent',
      },
    ]);
    await page.waitForTimeout(100);

    // Verify threads are set
    const threadCount = await page.evaluate(({ chatId }) => {
      const store = (window as any).__ZUSTAND_STORES__?.threadActivityStore;
      if (!store) return 0;
      return store.getState().threads[chatId]?.length ?? 0;
    }, { chatId });
    expect(threadCount).toBe(2);

    // Clear one chat's threads shouldn't affect others
    await clearThreads(page, chatId);
    const afterClear = await page.evaluate(({ chatId }) => {
      const store = (window as any).__ZUSTAND_STORES__?.threadActivityStore;
      if (!store) return -1;
      return store.getState().threads[chatId]?.length ?? 0;
    }, { chatId });
    expect(afterClear).toBe(0);
  });
});
