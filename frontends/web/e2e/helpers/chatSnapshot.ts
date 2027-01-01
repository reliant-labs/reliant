import { expect, type Page } from '@playwright/test';
import { create, toBinary, type MessageInitShape } from '@bufbuild/protobuf';

import type { MessageSchema } from '../../src/gen/reliant/v1/chat_pb';
import { ChatStreamEventSchema } from '../../src/gen/reliant/v1/streaming_pb';
import { DEPLOY_CHAT, mockAppsBackend } from '../appsMocks';
import { onceLoaded } from './onceLoaded';

function frame(bytes: Uint8Array): Buffer {
  const header = Buffer.alloc(5);
  header.writeUInt32BE(bytes.length, 1);
  return Buffer.concat([header, bytes]);
}
const endStream = Buffer.from([2, 0, 0, 0, 2, 123, 125]);

type SnapshotMessage = MessageInitShape<typeof MessageSchema>;

/** Opens the deploy chat from the chat list. */
export async function openDeployChat(page: Page) {
  const title = page.getByText(DEPLOY_CHAT.title, { exact: true });
  await onceLoaded(page, (t) => expect(title).toBeVisible(t));
  await title.click();
}

/** Serves the deploy chat with `messages` as its stream snapshot. */
export async function mockChatSnapshot(page: Page, messages: SnapshotMessage[]) {
  await mockAppsBackend(page);
  await page.route('**/reliant.v1.StreamingService/StreamChatUpdates', (route) => {
    const snapshot = create(ChatStreamEventSchema, {
      event: {
        case: 'snapshot',
        value: { messages, latestSequence: BigInt(messages.length) },
      },
    });
    return route.fulfill({
      contentType: 'application/connect+proto',
      body: Buffer.concat([frame(toBinary(ChatStreamEventSchema, snapshot)), endStream]),
    });
  });
}
