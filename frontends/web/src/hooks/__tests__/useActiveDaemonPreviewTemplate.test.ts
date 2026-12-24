import { create } from '@bufbuild/protobuf';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const getDaemon = vi.fn();

import { setTransport } from '../../lib/connect';
import { mockTransport } from '../../lib/test-utils';
import { cpDaemonHandlers } from '../../test/cpDaemonTransport';
import { DaemonInfoSchema, DaemonStatus, ListDaemonsResponseSchema } from '../../gen/reliant/v1/daemon_registry_pb';
import { queryClient } from '../../lib/query-client';
import { DAEMON_LIST_QUERY_KEY } from '../daemon-registry-queries';
import { readActiveDaemonPreviewTemplate } from '../useActiveDaemonPreviewTemplate';

const TEMPLATE = 'https://{port}-d1.workspaces.example.com';

function seedDaemons(...daemons: { daemonId: string; daemonType: string; status: DaemonStatus; previewTunnelOpen?: boolean }[]) {
  queryClient.setQueryData(
    DAEMON_LIST_QUERY_KEY,
    create(ListDaemonsResponseSchema, { daemons: daemons.map((d) => create(DaemonInfoSchema, d)) }),
  );
}

beforeEach(() => {
  // GetDaemon at the transport: the template reads it through the generated
  // DaemonService query options.
  setTransport(mockTransport(cpDaemonHandlers({ getDaemon: (req: { daemonId: string }) => getDaemon(req.daemonId) })));
  getDaemon.mockReset();
  getDaemon.mockResolvedValue({ daemon: undefined, workspaceBaseDomain: TEMPLATE });
});

afterEach(() => {
  setTransport(null);
  queryClient.clear();
  Reflect.deleteProperty(window, 'electronAPI');
});

describe('readActiveDaemonPreviewTemplate', () => {
  it("is the active cloud daemon's template", async () => {
    seedDaemons(
      { daemonId: 'd0', daemonType: 'managed', status: DaemonStatus.DISCONNECTED },
      { daemonId: 'd1', daemonType: 'managed', status: DaemonStatus.ACTIVE },
    );
    expect(await readActiveDaemonPreviewTemplate()).toBe(TEMPLATE);
    expect(getDaemon).toHaveBeenCalledWith('d1');
  });

  it("is a self-hosted daemon's while its preview tunnel is open", async () => {
    seedDaemons({ daemonId: 'd1', daemonType: 'self_hosted', status: DaemonStatus.ACTIVE, previewTunnelOpen: true });
    expect(await readActiveDaemonPreviewTemplate()).toBe(TEMPLATE);
    expect(getDaemon).toHaveBeenCalledWith('d1');
  });

  it('is undefined for the daemon on this computer, tunnel or not', async () => {
    Object.defineProperty(window, 'electronAPI', { configurable: true, value: { getLocalDaemonId: async () => 'd1' } });
    seedDaemons({ daemonId: 'd1', daemonType: 'self_hosted', status: DaemonStatus.ACTIVE, previewTunnelOpen: true });
    expect(await readActiveDaemonPreviewTemplate()).toBeUndefined();
    expect(getDaemon).not.toHaveBeenCalled();
  });

  it('is undefined for a self-hosted daemon with no preview tunnel', async () => {
    seedDaemons({ daemonId: 'd1', daemonType: 'self_hosted', status: DaemonStatus.ACTIVE });
    expect(await readActiveDaemonPreviewTemplate()).toBeUndefined();
    expect(getDaemon).not.toHaveBeenCalled();
  });

  it('is undefined when the control plane cannot say', async () => {
    seedDaemons({ daemonId: 'd1', daemonType: 'managed', status: DaemonStatus.ACTIVE });
    getDaemon.mockRejectedValue(new Error('unavailable'));
    expect(await readActiveDaemonPreviewTemplate()).toBeUndefined();
  });

  it('is undefined before the daemon list is loaded', async () => {
    expect(await readActiveDaemonPreviewTemplate()).toBeUndefined();
  });
});
