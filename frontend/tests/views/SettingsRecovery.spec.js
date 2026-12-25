/* SPDX-License-Identifier: AGPL-3.0-or-later */
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getOwnerProfile: vi.fn(),
    getRecoveryPhrase: vi.fn(),
    logoutUser: vi.fn(),
  },
}));

import SettingsRecovery from '@/views/Settings/Recovery.vue';
import { warpnetService } from '@/service/service';

const routerPush = vi.fn();

const renderPage = () => render(SettingsRecovery, {
  global: {
    mocks: { $router: { push: routerPush } },
    stubs: { SideNav: true, DefaultRightBar: true },
  },
});

describe('Settings/Recovery.vue', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    warpnetService.logoutUser.mockResolvedValue();
  });

  it('shows the phrase only for the right login and password', async () => {
    warpnetService.getRecoveryPhrase.mockRejectedValueOnce(new Error('wrong username or password'));
    warpnetService.getRecoveryPhrase.mockResolvedValueOnce(Array.from({ length: 24 }, (_, i) => `word${i}`).join(' '));
    renderPage();

    const show = screen.getByRole('button', { name: 'Show the recovery phrase' });
    expect(show).toBeDisabled();
    await fireEvent.update(screen.getByLabelText('Password'), 'Wrong1234$');
    expect(show).toBeDisabled();
    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.click(show);
    expect(await screen.findByText('wrong username or password')).toBeInTheDocument();

    await fireEvent.update(screen.getByLabelText('Password'), 'Right1234$');
    await fireEvent.click(show);
    expect(await screen.findByText('word23')).toBeInTheDocument();
    expect(warpnetService.getRecoveryPhrase).toHaveBeenLastCalledWith('alice', 'Right1234$');
  });

  it('signs out to change the login and password only after the warning is confirmed', async () => {
    renderPage();

    await fireEvent.click(screen.getByRole('button', { name: 'Change login and password' }));
    expect(warpnetService.logoutUser).not.toHaveBeenCalled();
    await fireEvent.click(await screen.findByRole('button', { name: 'Sign out' }));

    await waitFor(() => expect(routerPush).toHaveBeenCalledWith({ name: 'Root', query: { mode: 'change-password' } }));
    expect(warpnetService.logoutUser).toHaveBeenCalledTimes(1);
  });
});
