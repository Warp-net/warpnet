/* SPDX-License-Identifier: AGPL-3.0-or-later */
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getOwnerProfile: vi.fn(),
    getRecoveryPhrase: vi.fn(),
    logoutUser: vi.fn(),
    restoreAccount: vi.fn(),
    followUser: vi.fn(),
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
    warpnetService.getRecoveryPhrase.mockResolvedValueOnce({ phrase: Array.from({ length: 24 }, (_, i) => `word${i}`).join(' ') });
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
    finish({ phrase: 'words' });
  });

  it('forgets the login and password once the phrase is shown, and says so after the confirm', async () => {
    const phrase = Array.from({ length: 24 }, (_, i) => `word${i}`).join(' ');
    warpnetService.getRecoveryPhrase.mockResolvedValueOnce({ phrase });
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

  it.each([[true, 1], [false, 0]])('warns that the phrase of an older account works only here: %s', async (isOnlyForThisDevice, warnings) => {
    warpnetService.getRecoveryPhrase.mockResolvedValueOnce({ phrase: 'first second', isOnlyForThisDevice });
    renderPage();
    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Password'), 'Right1234$');
    await fireEvent.click(screen.getByRole('button', { name: 'Show the recovery phrase' }));
    expect(await screen.findByText('second')).toBeInTheDocument();
    expect(screen.queryAllByText(/^This phrase works only on this device/)).toHaveLength(warnings);
  });

  it('advises an account with an old node ID to change the login and password', async () => {
    warpnetService.getRecoveryPhrase.mockResolvedValueOnce({ phrase: 'first second', isSimpleNodeId: true });
    renderPage();
    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Password'), 'Right1234$');
    await fireEvent.click(screen.getByRole('button', { name: 'Show the recovery phrase' }));
    expect(await screen.findByText(/^Your node ID was made the old way/)).toBeInTheDocument();
  });

  it('brings back what a restore missed and asks before following', async () => {
    warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'user' });
    warpnetService.restoreAccount.mockResolvedValueOnce({ tweets_count: 4, followers_count: 1, unsigned_tweets_count: 2, followings: [{ user: { id: 'bob', username: 'bob' } }] });
    renderPage();
    await fireEvent.click(screen.getByLabelText(/^Also take tweets without your signature/));
    await fireEvent.click(screen.getByRole('button', { name: 'Ask other nodes' }));

    expect(await screen.findByText('Tweets back: 4, followers back: 1. Left out without a signature: 2.')).toBeInTheDocument();
    expect(warpnetService.restoreAccount).toHaveBeenCalledWith('user', { isUnsignedAllowed: true });
    await fireEvent.click(await screen.findByRole('button', { name: 'Skip' }));
    expect(warpnetService.followUser).not.toHaveBeenCalled();
    expect(await screen.findByRole('button', { name: 'Ask other nodes' })).toBeEnabled();
  });
});
