/* SPDX-License-Identifier: AGPL-3.0-or-later */
import { describe, it, expect, beforeEach, vi } from 'vitest';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getOwnerProfile: vi.fn(),
  },
}));

import router from '@/router';
import { warpnetService } from '@/service/service';

describe('router /wallet entry', () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'alice', network: 'testnet', wallet: false });
    await router.push('/settings');
  });

  it('opens the wallet once it is turned on', async () => {
    warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'alice', network: 'testnet', wallet: true });
    await router.push('/wallet');
    expect(router.currentRoute.value.name).toBe('Wallet');
  });

  it('leads to the switch in Settings while the wallet is off', async () => {
    await router.push('/wallet');
    expect(router.currentRoute.value.name).toBe('SettingsWallet');
  });

  it.each(['warpnet', 'mainnet'])('opens on the production network %s', async (network) => {
    warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'alice', network, wallet: true });
    await router.push('/wallet');
    expect(router.currentRoute.value.name).toBe('Wallet');
  });

  it('leads to the switch in Settings on the production network while the wallet is off', async () => {
    warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'alice', network: 'warpnet', wallet: false });
    await router.push('/wallet');
    expect(router.currentRoute.value.name).toBe('SettingsWallet');
  });

  it('stays out of reach on a local network even when turned on', async () => {
    warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'alice', network: 'devnet', wallet: true });
    await router.push('/wallet');
    expect(router.currentRoute.value.name).toBe('Root');
  });
});
