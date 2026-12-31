import { describe, it, expect, beforeAll, afterAll, beforeEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    signInUser: vi.fn(),
    restoreAccount: vi.fn(),
    followUser: vi.fn(),
    logoutUser: vi.fn(),
    isDesktopNode: vi.fn(() => true),
    dataLocation: vi.fn(),
    deleteData: vi.fn(),
  },
}));

import LogInComponent from '@/components/LogInComponent.vue';
import { warpnetService } from '@/service/service';

const routerPush = vi.fn();

const renderLogin = (query = {}, props = {}) =>
  render(LogInComponent, {
    props,
    global: {
      mocks: {
        $router: { push: routerPush },
        $route: { query },
      },
      stubs: { ProgressBar: true },
    },
  });

let consoleSpy;
beforeAll(() => {
  consoleSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
});
afterAll(() => {
  consoleSpy.mockRestore();
});

beforeEach(() => {
  vi.clearAllMocks();
  warpnetService.signInUser.mockResolvedValue(undefined);
});

describe('LogInComponent', () => {
  it('renders username and password fields with a login button', () => {
    renderLogin();

    expect(screen.getByLabelText(/Login/i)).toBeInTheDocument();
    expect(screen.getByLabelText(/Password/i)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Log in/i })).toBeInTheDocument();
  });

  it('starts with empty inputs and no error visible', () => {
    renderLogin();

    expect(screen.getByLabelText(/Login/i)).toHaveValue('');
    expect(screen.getByLabelText(/Password/i)).toHaveValue('');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('lets the user type into the username and password fields', async () => {
    renderLogin();

    const username = screen.getByLabelText(/Login/i);
    const password = screen.getByLabelText(/Password/i);

    await fireEvent.update(username, 'alice');
    await fireEvent.update(password, 's3cret');

    expect(username).toHaveValue('alice');
    expect(password).toHaveValue('s3cret');
  });

  it('uses a password input type for the password field', () => {
    renderLogin();

    expect(screen.getByLabelText(/Password/i)).toHaveAttribute(
      'type',
      'password'
    );
  });

  it('calls signInUser with the entered credentials when Log in is clicked', async () => {
    renderLogin();

    await fireEvent.update(screen.getByLabelText(/Login/i), 'alice');
    await fireEvent.update(screen.getByLabelText(/Password/i), 's3cret');
    await fireEvent.click(screen.getByRole('button', { name: /Log in/i }));

    await waitFor(() => {
      expect(warpnetService.signInUser).toHaveBeenCalledWith({
        username: 'alice',
        password: 's3cret',
      });
    });
  });

  it('navigates to Home on successful sign in', async () => {
    renderLogin();

    await fireEvent.update(screen.getByLabelText(/Login/i), 'alice');
    await fireEvent.update(screen.getByLabelText(/Password/i), 's3cret');
    await fireEvent.click(screen.getByRole('button', { name: /Log in/i }));

    await waitFor(() => {
      expect(routerPush).toHaveBeenCalledWith({ name: 'Home' });
    });
  });

  it('submits when the user presses Enter in the password field', async () => {
    renderLogin();

    await fireEvent.update(screen.getByLabelText(/Login/i), 'alice');
    const password = screen.getByLabelText(/Password/i);
    await fireEvent.update(password, 's3cret');
    await fireEvent.keyDown(password, { key: 'Enter', code: 'Enter' });

    await waitFor(() => {
      expect(warpnetService.signInUser).toHaveBeenCalledWith({
        username: 'alice',
        password: 's3cret',
      });
    });
  });

  it('hides the login button while the sign-in request is in flight', async () => {
    let resolveSignIn;
    warpnetService.signInUser.mockReturnValue(
      new Promise((resolve) => {
        resolveSignIn = resolve;
      })
    );

    renderLogin();

    await fireEvent.update(screen.getByLabelText(/Login/i), 'alice');
    await fireEvent.update(screen.getByLabelText(/Password/i), 's3cret');
    await fireEvent.click(screen.getByRole('button', { name: /Log in/i }));

    await waitFor(() => {
      expect(
        screen.queryByRole('button', { name: /Log in/i })
      ).not.toBeInTheDocument();
    });

    resolveSignIn();
    await waitFor(() => {
      expect(
        screen.getByRole('button', { name: /Log in/i })
      ).toBeInTheDocument();
    });
  });

  it('shows an error alert when sign-in fails and restores the login button', async () => {
    warpnetService.signInUser.mockRejectedValue(new Error('Invalid password'));

    renderLogin();

    await fireEvent.update(screen.getByLabelText(/Login/i), 'alice');
    await fireEvent.update(screen.getByLabelText(/Password/i), 'wrong');
    await fireEvent.click(screen.getByRole('button', { name: /Log in/i }));

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(/Invalid password/);
    expect(routerPush).not.toHaveBeenCalled();
    expect(
      screen.getByRole('button', { name: /Log in/i })
    ).toBeInTheDocument();
  });

  it('falls back to a generic error message when the error has no message', async () => {
    warpnetService.signInUser.mockRejectedValue({});

    renderLogin();

    await fireEvent.click(screen.getByRole('button', { name: /Log in/i }));

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(/Unknown error during sign-in/i);
  });

  it('dismisses the error alert when the user clicks Dismiss', async () => {
    warpnetService.signInUser.mockRejectedValue(new Error('Invalid password'));

    renderLogin();

    await fireEvent.click(screen.getByRole('button', { name: /Log in/i }));

    const alert = await screen.findByRole('alert');
    expect(alert).toBeInTheDocument();

    await fireEvent.click(screen.getByRole('button', { name: /Dismiss/i }));

    await waitFor(() => {
      expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    });
  });

  it('hides any previous error when submitting again', async () => {
    warpnetService.signInUser.mockRejectedValueOnce(
      new Error('Invalid password')
    );

    renderLogin();

    await fireEvent.click(screen.getByRole('button', { name: /Log in/i }));
    expect(await screen.findByRole('alert')).toBeInTheDocument();

    // Second attempt succeeds and keeps the UI in flight until resolved.
    let resolveSignIn;
    warpnetService.signInUser.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveSignIn = resolve;
      })
    );

    await fireEvent.click(screen.getByRole('button', { name: /Log in/i }));

    await waitFor(() => {
      expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    });

    resolveSignIn();
  });

  it('submits with empty credentials and forwards them unchanged (edge case)', async () => {
    renderLogin();

    await fireEvent.click(screen.getByRole('button', { name: /Log in/i }));

    await waitFor(() => {
      expect(warpnetService.signInUser).toHaveBeenCalledWith({
        username: '',
        password: '',
      });
    });
  });

  it('sets a new login and password from the recovery phrase and shows the new phrase', async () => {
    const phrase = Array.from({ length: 24 }, (_, i) => `word${i}`).join(' ');
    warpnetService.signInUser.mockResolvedValue({ recoveryPhrase: phrase });
    renderLogin();

    await fireEvent.click(screen.getByRole('button', { name: /Forgot password\?/i }));
    await fireEvent.update(screen.getByLabelText('Recovery phrase'), 'old words');
    await fireEvent.update(screen.getByLabelText('New login'), 'carol');
    await fireEvent.update(screen.getByLabelText('New password'), 'N3w!pass');
    await fireEvent.click(screen.getByRole('button', { name: 'Set new login and password' }));

    expect(await screen.findByText('Your login and password are changed.')).toBeInTheDocument();
    expect(screen.getByText(/Destroy the old one: it no longer opens the account/)).toBeInTheDocument();
    expect(await screen.findByText('word23')).toBeInTheDocument();
    expect(warpnetService.signInUser).toHaveBeenCalledWith({
      recoveryPhrase: 'old words',
      username: 'carol',
      password: 'N3w!pass',
    });
    expect(routerPush).not.toHaveBeenCalled();
  });

  it('goes home after a reset that returns no phrase', async () => {
    warpnetService.signInUser.mockResolvedValue({});
    renderLogin();

    await fireEvent.click(screen.getByRole('button', { name: /Forgot password\?/i }));
    await fireEvent.update(screen.getByLabelText('Recovery phrase'), 'old words');
    await fireEvent.update(screen.getByLabelText('New login'), 'carol');
    await fireEvent.update(screen.getByLabelText('New password'), 'N3w!pass');
    await fireEvent.click(screen.getByRole('button', { name: 'Set new login and password' }));

    await waitFor(() => expect(routerPush).toHaveBeenCalledWith({ name: 'Home' }));
  });

  it('changes the login and password with the current pair and the new one', async () => {
    renderLogin();

    await fireEvent.click(screen.getByRole('button', { name: 'Change login and password' }));
    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Current password'), 'Old!pass1');
    await fireEvent.update(screen.getByLabelText('New login'), 'carol');
    await fireEvent.update(screen.getByLabelText('New password'), 'N3w!pass');
    await fireEvent.click(screen.getByRole('button', { name: 'Change login and password' }));

    await waitFor(() => {
      expect(warpnetService.signInUser).toHaveBeenCalledWith({
        username: 'alice',
        password: 'Old!pass1',
        newLogin: 'carol',
        newPassword: 'N3w!pass',
      });
    });
    expect(routerPush).toHaveBeenCalledWith({ name: 'Home' });
  });

  it('opens on the change when Settings sends the user there', () => {
    renderLogin({ mode: 'change-password' });

    expect(screen.getByLabelText('Current password')).toBeInTheDocument();
    expect(screen.getByLabelText('New login')).toBeInTheDocument();
    expect(screen.getByLabelText('New password')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Back to login/i })).toBeInTheDocument();
  });
});

describe('LogInComponent recovery edge cases', () => {
  it('sends one request however many times Enter is pressed while it runs', async () => {
    let finish;
    warpnetService.signInUser.mockReturnValue(new Promise((resolve) => { finish = resolve; }));
    renderLogin();

    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    const password = screen.getByLabelText('Password');
    await fireEvent.update(password, 'Old!pass1');
    for (let i = 0; i < 5; i++) {
      await fireEvent.keyDown(password, { key: 'Enter' });
    }
    expect(warpnetService.signInUser).toHaveBeenCalledTimes(1);
    finish();
  });

  it('starts every mode with empty fields, so a login never leaks into a new one', async () => {
    renderLogin();
    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Password'), 'Old!pass1');

    await fireEvent.click(screen.getByRole('button', { name: /Forgot password\?/i }));
    expect(screen.getByLabelText('New login')).toHaveValue('');
    expect(screen.getByLabelText('New password')).toHaveValue('');

    await fireEvent.update(screen.getByLabelText('New login'), 'carol');
    await fireEvent.click(screen.getByRole('button', { name: /Back to login/i }));
    await fireEvent.click(screen.getByRole('button', { name: 'Change login and password' }));
    for (const label of ['Login', 'Current password', 'New login', 'New password']) {
      expect(screen.getByLabelText(label)).toHaveValue('');
    }
  });

  it('walks the change form with Enter and submits from the last field', async () => {
    renderLogin({ mode: 'change-password' });

    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Current password'), 'Old!pass1');
    await fireEvent.keyDown(screen.getByLabelText('Current password'), { key: 'Enter' });
    expect(screen.getByLabelText('New login')).toHaveFocus();
    expect(warpnetService.signInUser).not.toHaveBeenCalled();

    await fireEvent.update(screen.getByLabelText('New login'), 'carol');
    await fireEvent.keyDown(screen.getByLabelText('New login'), { key: 'Enter' });
    expect(screen.getByLabelText('New password')).toHaveFocus();
    expect(warpnetService.signInUser).not.toHaveBeenCalled();

    await fireEvent.update(screen.getByLabelText('New password'), 'N3w!pass');
    await fireEvent.keyDown(screen.getByLabelText('New password'), { key: 'Enter' });
    await waitFor(() => expect(warpnetService.signInUser).toHaveBeenCalledTimes(1));
  });

  it('keeps the phrase in place after a refused reset so it can be fixed and resent', async () => {
    warpnetService.signInUser.mockRejectedValueOnce(new Error('authentication failed: wrong recovery phrase'));
    renderLogin();

    await fireEvent.click(screen.getByRole('button', { name: /Forgot password\?/i }));
    await fireEvent.update(screen.getByLabelText('Recovery phrase'), 'almost right words');
    await fireEvent.update(screen.getByLabelText('New login'), 'carol');
    await fireEvent.update(screen.getByLabelText('New password'), 'N3w!pass');
    await fireEvent.click(screen.getByRole('button', { name: 'Set new login and password' }));

    expect(await screen.findByRole('alert')).toHaveTextContent('wrong recovery phrase');
    expect(screen.getByLabelText('Recovery phrase')).toHaveValue('almost right words');
    expect(routerPush).not.toHaveBeenCalled();
  });

  it('passes a messy phrase through as typed: the node cleans it up', async () => {
    warpnetService.signInUser.mockResolvedValue({});
    renderLogin();
    const messy = '  Void\n\nCOME\teffort  ';

    await fireEvent.click(screen.getByRole('button', { name: /Forgot password\?/i }));
    await fireEvent.update(screen.getByLabelText('Recovery phrase'), messy);
    await fireEvent.update(screen.getByLabelText('New login'), 'carol');
    await fireEvent.update(screen.getByLabelText('New password'), 'N3w!pass');
    await fireEvent.click(screen.getByRole('button', { name: 'Set new login and password' }));

    await waitFor(() => expect(warpnetService.signInUser).toHaveBeenCalledWith(expect.objectContaining({ recoveryPhrase: messy })));
  });

  it('never shows the old login, even if the node sends one', async () => {
    warpnetService.signInUser.mockResolvedValue({ login: 'alice', recoveryPhrase: 'new words' });
    renderLogin();

    await fireEvent.click(screen.getByRole('button', { name: /Forgot password\?/i }));
    await fireEvent.update(screen.getByLabelText('Recovery phrase'), 'old words');
    await fireEvent.update(screen.getByLabelText('New login'), 'carol');
    await fireEvent.update(screen.getByLabelText('New password'), 'N3w!pass');
    await fireEvent.click(screen.getByRole('button', { name: 'Set new login and password' }));

    expect(await screen.findByText('Your login and password are changed.')).toBeInTheDocument();
    expect(screen.queryByText('alice')).not.toBeInTheDocument();
  });

  it('scrolls to the reason when a change is refused', async () => {
    const scrolled = vi.fn();
    window.HTMLElement.prototype.scrollIntoView = scrolled;
    warpnetService.signInUser.mockRejectedValueOnce(new Error('the password is easy to guess'));
    renderLogin({ mode: 'change-password' });
    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Current password'), 'Old1234$');
    await fireEvent.update(screen.getByLabelText('New login'), 'carol');
    await fireEvent.update(screen.getByLabelText('New password'), 'Summer2026!');
    await fireEvent.click(screen.getByRole('button', { name: 'Change login and password' }));

    expect(await screen.findByRole('alert')).toHaveTextContent('the password is easy to guess');
    await waitFor(() => expect(scrolled).toHaveBeenCalled());
    delete window.HTMLElement.prototype.scrollIntoView;
  });

  it('uses password fields for every password, and reveals them all together', async () => {
    renderLogin({ mode: 'change-password' });
    const secrets = ['Current password', 'New password'].map((label) => screen.getByLabelText(label));
    secrets.forEach((input) => expect(input).toHaveAttribute('type', 'password'));
    expect(screen.getByLabelText('New login')).toHaveAttribute('autocomplete', 'off');

    await fireEvent.click(screen.getByRole('button', { name: /Reveal password/i }));
    secrets.forEach((input) => expect(input).toHaveAttribute('type', 'text'));
  });
});

describe('LogInComponent on a device with no account', () => {
  const found = { user: { id: 'user', username: 'alice' }, tweets_count: 3, followers_count: 2 };
  const search = { candidates: [{ user: { id: 'user', username: 'alice', bio: 'cats' }, peers_count: 2 }] };
  const pick = async () => fireEvent.click(await screen.findByRole('button', { name: 'Restore this account' }));

  it('restores by the login and password: waits for a node that knows the account, then logs in again', async () => {
    warpnetService.signInUser
      .mockResolvedValueOnce({ isRestoring: true, network: 'testnet' })
      .mockResolvedValueOnce({});
    warpnetService.restoreAccount.mockResolvedValueOnce({}).mockResolvedValueOnce(search).mockResolvedValueOnce(found);
    renderLogin({}, { isNewDevice: true });

    await fireEvent.click(screen.getByRole('button', { name: 'I remember my login and password' }));
    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Password'), 'Old1234$');
    await fireEvent.click(screen.getByRole('button', { name: 'Restore account' }));

    expect(await screen.findByText('Is this your account?')).toBeInTheDocument();
    expect(screen.getByText('cats')).toBeInTheDocument();
    expect(screen.getByText('Nodes that keep it: 2.')).toBeInTheDocument();
    expect(screen.getByText('Not signed: there is only the word of these nodes.')).toBeInTheDocument();
    expect(warpnetService.restoreAccount.mock.calls).toEqual([['', { isOldAccount: false }], ['', { isOldAccount: false }]]);
    await pick();

    await waitFor(() => expect(routerPush).toHaveBeenCalledWith({ name: 'Home' }));
    expect(warpnetService.signInUser).toHaveBeenNthCalledWith(1, { username: 'alice', password: 'Old1234$', isRestore: true });
    expect(warpnetService.restoreAccount).toHaveBeenLastCalledWith('user', { isOldAccount: false });
    expect(warpnetService.logoutUser).toHaveBeenCalledTimes(1);
    expect(warpnetService.signInUser).toHaveBeenNthCalledWith(2, { username: 'alice', password: 'Old1234$' });
    expect(screen.getByText('Found your account: alice.')).toBeInTheDocument();
    expect(screen.getByText('Followers back: 2.')).toBeInTheDocument();
  });

  it('restores by the phrase and shows the new phrase after the login with the new pair', async () => {
    warpnetService.signInUser
      .mockResolvedValueOnce({ isRestoring: true, recoveryPhrase: 'new words', network: 'testnet' })
      .mockResolvedValueOnce({});
    warpnetService.restoreAccount.mockResolvedValueOnce(search).mockResolvedValueOnce(found);
    renderLogin({}, { isNewDevice: true });

    await fireEvent.update(screen.getByLabelText('Recovery phrase'), 'old words');
    await fireEvent.update(screen.getByLabelText('New login'), 'carol');
    await fireEvent.update(screen.getByLabelText('New password'), 'N3w!pass');
    await fireEvent.click(screen.getByRole('button', { name: 'Restore account' }));

    await pick();

    expect(await screen.findByText(/^Here is your new recovery phrase\. Destroy the old one/)).toBeInTheDocument();
    expect(warpnetService.signInUser).toHaveBeenNthCalledWith(2, { username: 'carol', password: 'N3w!pass' });
    expect(routerPush).not.toHaveBeenCalled();
  });

  const startRestore = async () => {
    warpnetService.signInUser.mockResolvedValueOnce({ isRestoring: true, network: 'testnet' });
    renderLogin({}, { isNewDevice: true });
    await fireEvent.click(screen.getByRole('button', { name: 'I remember my login and password' }));
    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Password'), 'Old1234$');
    await fireEvent.click(screen.getByRole('button', { name: 'Restore account' }));
  };

  it('asks nodes for the old node ID only when the user says the account is old', async () => {
    let answer;
    warpnetService.restoreAccount
      .mockReturnValueOnce(new Promise((resolve) => { answer = resolve; }))
      .mockResolvedValueOnce(search)
      .mockResolvedValueOnce(found);
    await startRestore();

    await fireEvent.click(await screen.findByRole('button', { name: 'My account is older' }));
    expect(screen.getByText('The search among older accounts starts when this one ends: in two minutes or less.')).toBeInTheDocument();
    expect(screen.queryByText('Searching among older accounts too.')).not.toBeInTheDocument();
    answer({});
    await pick();
    expect(warpnetService.restoreAccount.mock.calls).toEqual([
      ['', { isOldAccount: false }], ['', { isOldAccount: true }], ['user', { isOldAccount: true }],
    ]);
  });

  it('picks an account the ordinary search found without the older ones, whatever was asked for next', async () => {
    let answer;
    warpnetService.restoreAccount.mockReturnValueOnce(new Promise((resolve) => { answer = resolve; })).mockResolvedValueOnce(found);
    await startRestore();
    await fireEvent.click(await screen.findByRole('button', { name: 'My account is older' }));
    answer(search);
    await pick();

    await waitFor(() => expect(routerPush).toHaveBeenCalledWith({ name: 'Home' }));
    expect(warpnetService.restoreAccount.mock.calls).toEqual([['', { isOldAccount: false }], ['user', { isOldAccount: false }]]);
  });

  it('lets the user search further when no account is theirs', async () => {
    const signed = { candidates: [{ user: { id: 'mine', username: 'real alice' }, peers_count: 1, is_signed: true, is_online: true }] };
    warpnetService.restoreAccount.mockResolvedValueOnce(search).mockResolvedValueOnce(signed);
    await startRestore();

    await fireEvent.click(await screen.findByRole('button', { name: 'None of these: search further' }));
    expect(await screen.findByText('real alice')).toBeInTheDocument();
    expect(screen.getByText("Signed with your account's key: the account is yours.")).toBeInTheDocument();
    expect(screen.getByText('The profile itself is not signed: check the name and the text.')).toBeInTheDocument();
    expect(screen.getByText(/^A device with this account is online now/)).toBeInTheDocument();
    expect(warpnetService.logoutUser).not.toHaveBeenCalled();
  });

  it('follows again only the people the user ticks', async () => {
    const followings = [
      { id: 'ann', username: 'ann' },
      { id: 'bob', username: 'bob' },
      { id: 'eve', username: 'fake friend' },
    ];
    warpnetService.restoreAccount.mockResolvedValueOnce(search).mockResolvedValueOnce({ ...found, followings, skipped_tweets_count: 7 });
    warpnetService.followUser.mockResolvedValue(undefined);
    await startRestore();
    await pick();

    const follow = await screen.findByRole('button', { name: 'Follow the selected' });
    expect(follow).toBeDisabled();
    expect(screen.getByText(/^Tweets left out because nobody signed them: 7\./)).toBeInTheDocument();
    expect(routerPush).not.toHaveBeenCalled();
    await fireEvent.click(screen.getByLabelText(/^ann/));
    await fireEvent.click(screen.getByLabelText(/^bob/));
    await fireEvent.click(follow);

    await waitFor(() => expect(routerPush).toHaveBeenCalledWith({ name: 'Home' }));
    expect(warpnetService.followUser.mock.calls).toEqual([['ann'], ['bob']]);
  });

  it('lets the user pick another account after a failed restore', async () => {
    const two = { candidates: [{ user: { id: 'liar', username: 'liar' }, peers_count: 1 }, { user: { id: 'user', username: 'alice' }, peers_count: 1 }] };
    warpnetService.restoreAccount.mockResolvedValueOnce(two).mockRejectedValueOnce(new Error('two NodeId changes left one NodeId')).mockResolvedValueOnce(found);
    await startRestore();
    await fireEvent.click((await screen.findAllByRole('button', { name: 'Restore this account' }))[0]);

    expect(await screen.findByRole('alert')).toHaveTextContent('two NodeId changes left one NodeId');
    await fireEvent.click(screen.getAllByRole('button', { name: 'Restore this account' })[1]);

    await waitFor(() => expect(routerPush).toHaveBeenCalledWith({ name: 'Home' }));
    expect(warpnetService.restoreAccount).toHaveBeenLastCalledWith('user', { isOldAccount: false });
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('waits for a restore the node goes on with after the page lost its answer, then logs in', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const running = () => new Error('a restore is already running on this node');
    warpnetService.restoreAccount
      .mockResolvedValueOnce(search)
      .mockRejectedValueOnce(new Error('Connection to your Warpnet node was lost.'))
      .mockRejectedValueOnce(running())
      .mockRejectedValueOnce(running())
      .mockRejectedValueOnce(new Error('the account is already on this node'));
    try {
      await startRestore();
      await pick();
      expect(await screen.findByRole('alert')).toHaveTextContent('Connection to your Warpnet node was lost.');

      await pick();
      expect(await screen.findByText(/^The node goes on with the restore it began\./)).toBeInTheDocument();
      expect(screen.queryByRole('button', { name: 'Stop and delete the data on this device' })).not.toBeInTheDocument();
      expect(routerPush).not.toHaveBeenCalled();
      await vi.advanceTimersByTimeAsync(5000);

      await waitFor(() => expect(routerPush).toHaveBeenCalledWith({ name: 'Home' }));
      expect(warpnetService.logoutUser).toHaveBeenCalledTimes(1);
      expect(warpnetService.signInUser).toHaveBeenLastCalledWith({ username: 'alice', password: 'Old1234$' });
    } finally {
      vi.useRealTimers();
    }
  });

  it('shows why the nodes refused the restore and offers to start over', async () => {
    warpnetService.signInUser.mockResolvedValueOnce({ isRestoring: true, network: 'testnet' });
    warpnetService.restoreAccount.mockRejectedValueOnce(new Error('peers name different users on this NodeId'));
    renderLogin({}, { isNewDevice: true });

    await fireEvent.click(screen.getByRole('button', { name: 'I remember my login and password' }));
    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Password'), 'Old1234$');
    await fireEvent.click(screen.getByRole('button', { name: 'Restore account' }));

    expect(await screen.findByRole('alert')).toHaveTextContent('peers name different users on this NodeId');
    expect(warpnetService.logoutUser).not.toHaveBeenCalled();
    await fireEvent.click(screen.getByRole('button', { name: 'Stop and delete the data on this device' }));
    expect(warpnetService.deleteData).toHaveBeenCalledTimes(1);
  });

  it('goes on restoring when a login lands in a store whose account is not found yet', async () => {
    warpnetService.signInUser.mockResolvedValueOnce({ isRestoring: true, network: 'warpnet' }).mockResolvedValueOnce({});
    warpnetService.restoreAccount.mockResolvedValueOnce(search).mockResolvedValueOnce(found);
    renderLogin();

    await fireEvent.update(screen.getByLabelText(/Login/i), 'alice');
    await fireEvent.update(screen.getByLabelText(/Password/i), 'Old1234$');
    await fireEvent.click(screen.getByRole('button', { name: /Log in/i }));

    await pick();
    await waitFor(() => expect(routerPush).toHaveBeenCalledWith({ name: 'Home' }));
    expect(warpnetService.restoreAccount).toHaveBeenCalledTimes(2);
  });

  it('warns not to turn anything off before and while the restore runs', async () => {
    const stayOn = 'Do not turn off the computer, put it to sleep or close the app until the restore is over: it can take up to half an hour.';
    warpnetService.signInUser.mockResolvedValueOnce({ isRestoring: true, network: 'testnet' });
    warpnetService.restoreAccount.mockReturnValueOnce(new Promise(() => {}));
    renderLogin({}, { isNewDevice: true });
    expect(screen.getByText(stayOn)).toBeInTheDocument();

    await fireEvent.click(screen.getByRole('button', { name: 'I remember my login and password' }));
    await fireEvent.update(screen.getByLabelText('Login'), 'alice');
    await fireEvent.update(screen.getByLabelText('Password'), 'Old1234$');
    await fireEvent.click(screen.getByRole('button', { name: 'Restore account' }));

    expect(await screen.findByTestId('restore-stay-on')).toHaveTextContent(stayOn);
  });

  it('tells the owner of a remote node not to stop the node', () => {
    warpnetService.isDesktopNode.mockReturnValueOnce(false);
    renderLogin({}, { isNewDevice: true });
    expect(screen.getByText(/the computer the node runs on, and do not stop the node/)).toBeInTheDocument();
  });

  it('goes back to the first screen', async () => {
    const { emitted } = renderLogin({}, { isNewDevice: true });
    await fireEvent.click(screen.getByRole('button', { name: 'Back' }));
    expect(emitted().cancel).toHaveLength(1);
  });
});
