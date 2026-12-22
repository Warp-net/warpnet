/* SPDX-License-Identifier: AGPL-3.0-or-later */
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getOwnerProfile: vi.fn(),
    isRecoveryEnabled: vi.fn(),
    newRecoveryPhrase: vi.fn(),
    deleteRecoveryPhrase: vi.fn(),
  },
}));

import SettingsRecovery from '@/views/Settings/Recovery.vue';
import { warpnetService } from '@/service/service';

const renderPage = () => render(SettingsRecovery, {
  global: {
    mocks: { $router: { push: vi.fn() } },
    stubs: { SideNav: true, DefaultRightBar: true },
  },
});

describe('Settings/Recovery.vue', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    warpnetService.deleteRecoveryPhrase.mockResolvedValue();
  });

  it('offers to turn recovery on for a password-only account', async () => {
    warpnetService.isRecoveryEnabled.mockResolvedValue(false);
    warpnetService.newRecoveryPhrase.mockResolvedValue('twelve words');
    renderPage();

    await screen.findByText(/Recovery is off/);
    expect(screen.queryByRole('button', { name: 'Turn off recovery' })).not.toBeInTheDocument();
    await fireEvent.click(screen.getByRole('button', { name: 'Turn on recovery' }));

    await waitFor(() => expect(warpnetService.newRecoveryPhrase).toHaveBeenCalled());
  });

  it('turns recovery off only after the warning is confirmed', async () => {
    warpnetService.isRecoveryEnabled.mockResolvedValue(true);
    renderPage();

    await screen.findByText(/Recovery is on/);
    await fireEvent.click(screen.getByRole('button', { name: 'Turn off recovery' }));
    expect(warpnetService.deleteRecoveryPhrase).not.toHaveBeenCalled();
    await fireEvent.click(await screen.findByRole('button', { name: 'Turn off' }));

    await screen.findByText(/Recovery is off/);
    expect(warpnetService.deleteRecoveryPhrase).toHaveBeenCalledTimes(1);
    expect(screen.getByRole('button', { name: 'Turn on recovery' })).toBeInTheDocument();
  });
});
