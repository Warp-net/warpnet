/* SPDX-License-Identifier: AGPL-3.0-or-later */
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { render, screen } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getOwnerProfile: vi.fn(),
    getNetworkSettings: vi.fn(),
    getNodeInfo: vi.fn(),
  },
}));
vi.mock('@/lib/toast', () => ({ toast: { error: vi.fn() } }));

import SettingsNetwork from '@/views/Settings/Network.vue';
import { warpnetService } from '@/service/service';

const renderWith = async (info) => {
  warpnetService.getNodeInfo.mockResolvedValue(info);
  render(SettingsNetwork, {
    global: {
      mocks: { $router: { push: vi.fn() } },
      stubs: { SideNav: true, DefaultRightBar: { template: '<aside><slot /></aside>' }, Loader: true },
    },
  });
  return screen.findByTestId('network-access');
};

describe('Settings/Network.vue', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    warpnetService.getNetworkSettings.mockResolvedValue({ host_v4: '0.0.0.0', host_v6: '::', port: '4007', bootstrap: [] });
  });

  it.each([
    [{ reachability: 'public', relay_state: 'waiting' }, 'Reachable directly', false],
    [{ reachability: 'private', relay_state: 'running' }, 'Reachable only through a relay', true],
    [{ reachability: 'private', relay_state: 'waiting' }, 'Not reachable from outside', true],
    [{ reachability: 'unknown', relay_state: 'waiting' }, 'Checking access from outside', false],
  ])('tells how the node is reached: %o', async (info, title, isHelpShown) => {
    const access = await renderWith(info);

    expect(access).toHaveTextContent(title);
    expect(!!screen.queryByText('How to open the port at home')).toBe(isHelpShown);
    if (isHelpShown) expect(await screen.findByText(/forward TCP port 4007/)).toBeInTheDocument();
  });
});
