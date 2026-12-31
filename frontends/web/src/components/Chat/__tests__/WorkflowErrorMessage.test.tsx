import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { act } from 'react';
import { describe, expect, it } from 'vitest';
import { ChatActivity } from '../../../gen/reliant/v1/chat_pb';
import { useActivityStore } from '../../../store/activityStore';
import { WorkflowErrorMessage } from '../WorkflowErrorMessage';
import type { ErrorUpdate } from '../../../types/streaming';

const TEMPORAL_WRAPPED_ERROR =
  'activity error (type: CallLLM, scheduledEventID: 104, startedEventID: 105, identity: 53948@host): ' +
  'failed to stream LLM response: upstream connection reset';

// The real incident: a DNS lookup failure whose URL happens to name
// api.anthropic.com. Nothing about it is an auth problem.
const DNS_FAILURE_ERROR =
  'activity error (type: CallLLM, scheduledEventID: 11114, startedEventID: 11134, identity: 72192.24cadda2@Seans-MacBook-Pro-2.local): failed to stream LLM response: LLM streaming error: Post "https://api.anthropic.com/v1/messages?beta=true": dial tcp: lookup api.anthropic.com: no such host';

function createErrorUpdate(overrides: Partial<ErrorUpdate> = {}): ErrorUpdate {
  return {
    update_type: 'error',
    id: 'error-1',
    chat_id: 'chat-1',
    activity_type: 'V2_CallLLM',
    activity_id: 'activity-1',
    error_message: 'rate limit exceeded',
    timestamp: '2025-01-01T12:00:00.000Z',
    sequence_number: 1,
    ...overrides,
  };
}

// The sentences the server ends a queued run's error with, from its source.
const QUEUED_NOTES = [
  ...readFileSync(
    resolve(__dirname, '../../../../../../internal/workflow/runtime/activities/handlers/preflight_daemon.go'),
    'utf8',
  ).matchAll(/^const queued(?:ForMachine|Run)Note = "(.*)"$/gm),
].map((match) => match[1]);

describe('WorkflowErrorMessage', () => {
  it('knows both sentences of the server', () => {
    expect(QUEUED_NOTES).toHaveLength(2);
  });

  it.each(QUEUED_NOTES)('says "%s" only while the chat is queued', async (note) => {
    const cause = "Your machine didn't come online within 6 hours. Check that it is running";
    useActivityStore.getState().setActivity('chat-1', ChatActivity.QUEUED_FOR_MACHINE);
    const { container } = render(
      <WorkflowErrorMessage
        error={createErrorUpdate({ activity_type: 'daemon_unavailable', error_message: `${cause}. ${note}` })}
      />
    );
    await userEvent.click(screen.getByTestId('workflow-error-chevron'));
    expect(container).toHaveTextContent(`${cause}. ${note}`);

    act(() => useActivityStore.getState().setActivity('chat-1', ChatActivity.IDLE));

    expect(container).toHaveTextContent(`${cause}.`);
    expect(container).not.toHaveTextContent(note);
  });

  it('renders retrying errors with retry status and warning styling cues', () => {
    render(
      <WorkflowErrorMessage
        error={createErrorUpdate({
          attempt_number: 2,
          max_attempts: 5,
          is_retrying: true,
        })}
      />
    );

    expect(screen.getByText('Rate limited by the AI provider')).toBeInTheDocument();
    expect(screen.getByText('Retrying (Attempt 2/5)')).toBeInTheDocument();
    expect(screen.getByTestId('rotate-cw')).toBeInTheDocument();
    expect(screen.queryByTestId('alert-triangle')).not.toBeInTheDocument();
  });

  it('renders exhausted errors without retrying label and with destructive styling cues', () => {
    render(
      <WorkflowErrorMessage
        error={createErrorUpdate({
          error_summary: 'Rate limited by the AI provider. Workflow paused — send a message to retry.',
          attempt_number: 5,
          max_attempts: 5,
          is_retrying: false,
        })}
      />
    );

    expect(
      screen.getByText('Rate limited by the AI provider. Workflow paused — send a message to retry.')
    ).toBeInTheDocument();
    expect(screen.getByText('Attempt 5/5')).toBeInTheDocument();
    expect(screen.getByTestId('alert-triangle')).toBeInTheDocument();
    expect(screen.queryByTestId('rotate-cw')).not.toBeInTheDocument();
    expect(screen.queryByText('Retrying (Attempt 5/5)')).not.toBeInTheDocument();
  });

  it('hides Temporal event bookkeeping in the expanded detail view', async () => {
    const user = userEvent.setup();
    render(
      <WorkflowErrorMessage
        error={createErrorUpdate({ error_message: TEMPORAL_WRAPPED_ERROR })}
      />
    );

    await user.click(screen.getByRole('button', { name: /Click for details/ }));

    expect(
      screen.getByText('failed to stream LLM response: upstream connection reset')
    ).toBeInTheDocument();
    expect(screen.queryByText(/scheduledEventID/)).not.toBeInTheDocument();
    expect(screen.queryByText(/identity:/)).not.toBeInTheDocument();
  });

  it('reveals the untouched error string on demand', async () => {
    const user = userEvent.setup();
    render(
      <WorkflowErrorMessage
        error={createErrorUpdate({ error_message: TEMPORAL_WRAPPED_ERROR })}
      />
    );

    await user.click(screen.getByRole('button', { name: /Click for details/ }));
    await user.click(screen.getByRole('button', { name: 'Show raw error' }));

    expect(screen.getByText(TEMPORAL_WRAPPED_ERROR)).toBeInTheDocument();
  });

  it('calls a DNS failure a network problem, not an expired Claude session', () => {
    render(
      <WorkflowErrorMessage
        error={createErrorUpdate({
          activity_type: 'CallLLM',
          error_message: DNS_FAILURE_ERROR,
        })}
      />
    );

    expect(screen.queryByText(/session expired/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/reconnect/i)).not.toBeInTheDocument();
    expect(
      screen.getByText(
        'Cannot reach the AI provider — check your network connection. Workflow paused — send a message to retry.'
      )
    ).toBeInTheDocument();
  });

  it('keeps the timestamp and the expand control inside the header button row', () => {
    render(<WorkflowErrorMessage error={createErrorUpdate()} />);

    const header = screen.getByRole('button', { name: /Click for details/ });
    const timestamp = screen.getByTestId('workflow-error-timestamp');
    const chevron = screen.getByTestId('workflow-error-chevron');

    expect(header).toContainElement(timestamp);
    expect(header).toContainElement(chevron);
    expect(header).toContainElement(screen.getByText('Rate limited by the AI provider'));
    // One row: the summary, timestamp and chevron share a single flex parent.
    expect(timestamp.parentElement).toBe(chevron.parentElement);
  });

  // A payload with no error_summary (written before the backend set one)
  // falls back to the client-side reading, which must agree with the backend.
  it('names a database timeout, not the AI provider', () => {
    render(
      <WorkflowErrorMessage
        error={createErrorUpdate({
          activity_type: 'ApprovalCreate',
          error_message:
            'failed to mark chat unread: update chat unread: update chats: timeout: context deadline exceeded',
        })}
      />
    );

    expect(screen.getByText('The database took too long to answer, so this step timed out')).toBeInTheDocument();
    expect(screen.queryByText(/AI provider/)).not.toBeInTheDocument();
  });

  it('calls a timeout in a step that calls no provider that step’s', () => {
    render(
      <WorkflowErrorMessage
        error={createErrorUpdate({
          activity_type: 'ExecuteTools',
          error_message: 'execute tools: context deadline exceeded',
        })}
      />
    );

    expect(screen.getByText('A tool call took too long and timed out')).toBeInTheDocument();
  });

  it('keeps the provider message for an LLM call that timed out', () => {
    render(
      <WorkflowErrorMessage
        error={createErrorUpdate({ error_message: 'context deadline exceeded: timeout waiting for LLM response' })}
      />
    );

    expect(screen.getByText('Request to the AI provider timed out')).toBeInTheDocument();
  });

  it('omits the raw toggle when there is no scaffolding to strip', async () => {
    const user = userEvent.setup();
    render(
      <WorkflowErrorMessage
        error={createErrorUpdate({ error_message: 'plain failure with no wrapper' })}
      />
    );

    await user.click(screen.getByRole('button', { name: /Click for details/ }));

    expect(screen.getByText('plain failure with no wrapper')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Show raw error' })).not.toBeInTheDocument();
  });
});
