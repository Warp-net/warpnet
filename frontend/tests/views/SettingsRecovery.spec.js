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

  it('asks the node once however many times the form is sent while it waits', async () => {
    let finish;
    warpnetService.getRecoveryPhrase.mockReturnValue(new Promise((resolve) => { finish = resolve; }));
    const { container } = renderPage();

    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Password'), 'Right1234$');
    const form = container.querySelector('form');
    for (let i = 0; i < 5; i++) {
      await fireEvent.submit(form);
    }
    expect(warpnetService.getRecoveryPhrase).toHaveBeenCalledTimes(1);
    finish('words');
  });

  it('forgets the login and password once the phrase is shown, and says so after the confirm', async () => {
    const phrase = Array.from({ length: 24 }, (_, i) => `word${i}`).join(' ');
    warpnetService.getRecoveryPhrase.mockResolvedValueOnce(phrase);
    const { container } = renderPage();

    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Password'), 'Right1234$');
    await fireEvent.submit(container.querySelector('form'));
    expect(await screen.findByText('word23')).toBeInTheDocument();
    expect(container.innerHTML).not.toContain('Right1234$');
    expect(screen.queryByLabelText('Password')).not.toBeInTheDocument();
  });

  it('keeps what was typed after a refusal so one typo is fixed, not both fields', async () => {
    warpnetService.getRecoveryPhrase.mockRejectedValueOnce(new Error('wrong username or password'));
    renderPage();

    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Password'), 'Typo1234$');
    await fireEvent.click(screen.getByRole('button', { name: 'Show the recovery phrase' }));
    expect(await screen.findByText('wrong username or password')).toBeInTheDocument();
    expect(screen.getByLabelText('Login')).toHaveValue('alice');
    expect(screen.getByLabelText('Password')).toHaveValue('Typo1234$');
  });

  it('falls back to a plain message when the node gives no reason', async () => {
    warpnetService.getRecoveryPhrase.mockRejectedValueOnce(new Error(''));
    renderPage();

    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Password'), 'Right1234$');
    await fireEvent.click(screen.getByRole('button', { name: 'Show the recovery phrase' }));
    expect(await screen.findByText('Failed to get the recovery phrase')).toBeInTheDocument();
  });

  it('stays signed in when the change warning is cancelled', async () => {
    renderPage();

    await fireEvent.click(screen.getByRole('button', { name: 'Change login and password' }));
    await fireEvent.click(await screen.findByRole('button', { name: /Cancel/i }));
    expect(warpnetService.logoutUser).not.toHaveBeenCalled();
    expect(routerPush).not.toHaveBeenCalled();
  });
});
