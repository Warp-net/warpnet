import { describe, it, expect, beforeAll, afterAll, beforeEach, vi } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getOwnerProfile: vi.fn(),
    getWallet: vi.fn(),
    getWalletAddress: vi.fn(),
    getWalletHistory: vi.fn(),
    getWalletContacts: vi.fn(),
    getImage: vi.fn(),
    sendFunds: vi.fn(),
    exportWalletKey: vi.fn(),
    stakeTrx: vi.fn(),
    unstakeTrx: vi.fn(),
    withdrawTrx: vi.fn(),
  },
}));

vi.mock('@/lib/qr', () => ({ buildQRCode: vi.fn(async () => 'data:image/png;base64,qr') }));

import Wallet from '@/views/Wallet.vue';
import { warpnetService } from '@/service/service';

const line = (re) => (_, el) =>
  !!el && el.tagName === 'P' && re.test(el.textContent.replace(/\s+/g, ' ').trim());

const deferred = () => {
  let resolve;
  const promise = new Promise((r) => { resolve = r; });
  return { promise, resolve };
};

const renderWallet = () =>
  render(Wallet, {
    global: {
      mocks: { $router: { back: vi.fn() } },
      stubs: {
        SideNav: true,
        DefaultRightBar: { template: '<aside><slot /></aside>' },
        Loader: { props: ['loading'], template: '<div v-if="loading" data-testid="loader"></div>' },
      },
    },
  });

const wallet = {
  address: 'TZEDAzs41eK4ipB9gaUnKbaWLvjyn2paQa',
  usdt_balance: '50000000',
  trx_balance: '100000000',
  decimals: 6,
  network: 'testnet',
  activated: true,
};

let logSpy, errSpy;
beforeAll(() => {
  logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
  errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
});
afterAll(() => {
  logSpy.mockRestore();
  errSpy.mockRestore();
});

beforeEach(() => {
  vi.clearAllMocks();
  warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'me' });
  warpnetService.getWallet.mockResolvedValue(wallet);
  warpnetService.getWalletAddress.mockResolvedValue({
    address: wallet.address,
    token: 'USDT',
    decimals: 6,
    network: 'testnet',
  });
  warpnetService.getWalletHistory.mockResolvedValue([]);
  warpnetService.getWalletContacts.mockResolvedValue([]);
  warpnetService.getImage.mockResolvedValue(null);
});

describe('Wallet.vue', () => {
  it('renders the page before any request answers', async () => {
    warpnetService.getWalletAddress.mockReturnValue(new Promise(() => {}));
    warpnetService.getWallet.mockReturnValue(new Promise(() => {}));
    warpnetService.getWalletHistory.mockReturnValue(new Promise(() => {}));
    warpnetService.getWalletContacts.mockReturnValue(new Promise(() => {}));
    renderWallet();
    expect(screen.getByText('Wallet')).toBeTruthy();
    expect(screen.getByText('Balance')).toBeTruthy();
    expect(screen.getByText('History')).toBeTruthy();
    expect(screen.getAllByText(line(/^— USDT$/)).length).toBe(1);
  });

  it('warns that the wallet is only for small amounts, whatever the node answers', async () => {
    warpnetService.getWallet.mockRejectedValue(new Error('node unreachable'));
    warpnetService.getWalletAddress.mockRejectedValue(new Error('node unreachable'));
    renderWallet();
    const text = screen.getAllByRole('note')[0].textContent.replace(/\s+/g, ' ');
    expect(text).toMatch(/Keep only small amounts here/);
    expect(text).toMatch(/small payments between Warpnet members and for sponsored tweets/);
    expect(text).toMatch(/not for savings/);
    expect(text).toMatch(/not liable for money lost from this wallet/);
  });

  it('shows the address while the balance is still loading', async () => {
    const slow = deferred();
    warpnetService.getWallet.mockReturnValue(slow.promise);
    renderWallet();
    await waitFor(() => expect(screen.getByText(wallet.address)).toBeTruthy());
    expect(screen.getByText(line(/^— USDT$/))).toBeTruthy();
    expect(warpnetService.getWalletAddress).toHaveBeenCalled();
    slow.resolve(wallet);
    await waitFor(() => expect(screen.getByText(line(/^50 USDT$/))).toBeTruthy());
  });

  it('keeps the address when the balance call fails', async () => {
    warpnetService.getWallet.mockRejectedValue(new Error('engine unavailable'));
    renderWallet();
    await waitFor(() => expect(screen.getByText('engine unavailable')).toBeTruthy());
    expect(screen.getByText(wallet.address)).toBeTruthy();
  });

  it('shows the history while the balance is still loading', async () => {
    const slow = deferred();
    warpnetService.getWallet.mockReturnValue(slow.promise);
    warpnetService.getWalletHistory.mockImplementation(async (_limit, asset) =>
      asset === 'TRX' ? [] : [{ tx: 'abc', asset: 'USDT', from: 'TFrom', to: 'TTo', value: '2000000', incoming: true }],
    );
    renderWallet();
    await waitFor(() => expect(screen.getByText(line(/^\+2 USDT$/))).toBeTruthy());
    expect(screen.queryByText(line(/^50 USDT$/))).toBeNull();
    slow.resolve(wallet);
    await waitFor(() => expect(screen.getByText(line(/^50 USDT$/))).toBeTruthy());
  });

  it('shows the balance while the contact sweep is still running', async () => {
    const slow = deferred();
    warpnetService.getWalletContacts.mockReturnValue(slow.promise);
    renderWallet();
    await waitFor(() => expect(screen.getByText(line(/^50 USDT$/))).toBeTruthy());
    expect(screen.getByText(/Looking for the wallets/)).toBeTruthy();
    slow.resolve([]);
    await waitFor(() => expect(screen.queryByText(/Looking for the wallets/)).toBeNull());
  });

  it('keeps the page up when the wallet call fails', async () => {
    warpnetService.getWallet.mockRejectedValue(new Error('engine unavailable'));
    renderWallet();
    await waitFor(() => expect(screen.getByText('engine unavailable')).toBeTruthy());
    expect(screen.getByText('History')).toBeTruthy();
  });

  it('keeps polling the history until the sent transfer solidifies', async () => {
    vi.useFakeTimers();
    try {
      warpnetService.sendFunds.mockResolvedValue({ tx: 'newtx' });
      warpnetService.getWalletHistory.mockResolvedValue([]);
      warpnetService.getWalletContacts.mockResolvedValue([
        { user_id: 'u2', username: 'Vadim', address: 'TMFCti1AJ7VYQ6QDetHHZu8AkfzMd3P5R6' },
      ]);
      renderWallet();
      await vi.waitFor(() => expect(screen.getByRole('button', { name: 'Send' }).disabled).toBe(false));

      await fireEvent.click(screen.getByRole('combobox'));
      await fireEvent.click(screen.getByRole('option', { name: /Vadim/ }));
      await fireEvent.update(screen.getByPlaceholderText('0.0'), '1');
      await fireEvent.click(screen.getByRole('button', { name: 'Send' }));
      await vi.waitFor(() => expect(warpnetService.sendFunds).toHaveBeenCalled());

      // one call per asset, so a poll costs two
      const afterSend = warpnetService.getWalletHistory.mock.calls.length;
      await vi.advanceTimersByTimeAsync(15000);
      expect(warpnetService.getWalletHistory.mock.calls.length).toBe(afterSend + 2);

      warpnetService.getWalletHistory.mockResolvedValue([
        { tx: 'newtx', asset: 'USDT', from: 'TMe', to: 'TThem', value: '1000000', incoming: false },
      ]);
      await vi.advanceTimersByTimeAsync(15000);
      const settled = warpnetService.getWalletHistory.mock.calls.length;
      await vi.advanceTimersByTimeAsync(60000);
      expect(warpnetService.getWalletHistory.mock.calls.length).toBe(settled);
    } finally {
      vi.useRealTimers();
    }
  });

  it('shows each recipient with an avatar and their id', async () => {
    warpnetService.getWalletContacts.mockResolvedValue([
      { user_id: 'peer-1', username: 'alice', address: 'TAlice', avatar_key: 'k1' },
      { user_id: 'peer-2', username: '', address: 'TBob' },
    ]);
    warpnetService.getImage.mockResolvedValue('data:image/png;base64,av');
    renderWallet();
    await waitFor(() => expect(warpnetService.getImage).toHaveBeenCalled());

    await fireEvent.click(screen.getByRole('combobox'));
    await waitFor(() => expect(screen.getAllByRole('option')[0].querySelector('img')).toBeTruthy());
    const options = screen.getAllByRole('option');
    expect(options.length).toBe(2);
    expect(options[0].textContent).toContain('alice');
    expect(options[0].textContent).toContain('peer-1');
    expect(options[0].querySelector('img').getAttribute('src')).toBe('data:image/png;base64,av');
    expect(warpnetService.getImage).toHaveBeenCalledWith({ userId: 'peer-1', key: 'k1' });

    expect(options[1].querySelector('img')).toBeNull();
    expect(options[1].textContent).toContain('peer-2');

    await fireEvent.click(options[0]);
    expect(screen.queryAllByRole('option').length).toBe(0);
    expect(screen.getByRole('combobox').textContent).toContain('alice');
    expect(screen.getByRole('combobox').textContent).toContain('peer-1');
  });

  it('refuses to send from an address that holds no TRX', async () => {
    warpnetService.getWallet.mockResolvedValue({ ...wallet, trx_balance: '0', activated: false });
    renderWallet();
    await waitFor(() => expect(screen.getByText(/You have no TRX/)).toBeTruthy());
    expect(screen.getByRole('button', { name: 'Send' }).disabled).toBe(true);
  });

  it('warns in red that an inactive wallet needs at least 1 TRX, and that USDT alone does not do it', async () => {
    warpnetService.getWallet.mockResolvedValue({ ...wallet, trx_balance: '0', activated: false });
    renderWallet();
    const alert = await screen.findByRole('alert');
    expect(alert.textContent).toContain('Your wallet is not active');
    expect(alert.textContent).toContain('at least 1 TRX');
    expect(alert.textContent).toContain('USDT alone');
  });

  it('does not mention USDT to an empty inactive wallet, nor warn an active one', async () => {
    warpnetService.getWallet.mockResolvedValue({
      ...wallet, usdt_balance: '0', trx_balance: '0', activated: false,
    });
    warpnetService.getWalletHistory.mockResolvedValue([]);
    const { unmount } = renderWallet();
    const alert = await screen.findByRole('alert');
    expect(alert.textContent).not.toContain('USDT alone');
    unmount();

    warpnetService.getWallet.mockResolvedValue(wallet);
    renderWallet();
    await screen.findByText(line(/TRX on deposit$/));
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('copies the address through the Clipboard API when the page is trusted with it', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
    renderWallet();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Copy address' })).toBeTruthy());

    await fireEvent.click(screen.getByRole('button', { name: 'Copy address' }));
    expect(writeText).toHaveBeenCalledWith(wallet.address);
    await waitFor(() => expect(screen.getByRole('button', { name: 'Copied' })).toBeTruthy());
    delete navigator.clipboard;
  });

  it('falls back to a selection copy when the page is served over plain HTTP', async () => {
    Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true });
    const execCommand = vi.fn().mockReturnValue(true);
    document.execCommand = execCommand;
    renderWallet();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Copy address' })).toBeTruthy());

    await fireEvent.click(screen.getByRole('button', { name: 'Copy address' }));
    expect(execCommand).toHaveBeenCalledWith('copy');
    await waitFor(() => expect(screen.getByRole('button', { name: 'Copied' })).toBeTruthy());
    expect(screen.queryByText(/cannot reach the clipboard/)).toBeNull();
    delete document.execCommand;
  });

  it('says so instead of going quiet when no copy path works', async () => {
    Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true });
    document.execCommand = vi.fn().mockReturnValue(false);
    renderWallet();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Copy address' })).toBeTruthy());

    await fireEvent.click(screen.getByRole('button', { name: 'Copy address' }));
    await waitFor(() => expect(screen.getByText(/cannot reach the clipboard/)).toBeTruthy());
    expect(screen.queryByRole('button', { name: 'Copied' })).toBeNull();
    delete document.execCommand;
  });

  it('sends the asset the user picked, in that asset\'s units', async () => {
    warpnetService.sendFunds.mockResolvedValue({ tx: 'trxtx' });
    warpnetService.getWalletContacts.mockResolvedValue([
      { user_id: 'peer-1', username: 'Vadim', address: 'TMFCti1AJ7VYQ6QDetHHZu8AkfzMd3P5R6' },
    ]);
    renderWallet();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Send' }).disabled).toBe(false));

    await fireEvent.click(screen.getByRole('button', { name: 'TRX' }));
    await fireEvent.click(screen.getByRole('combobox'));
    await fireEvent.click(screen.getByRole('option', { name: /Vadim/ }));
    await fireEvent.update(screen.getByPlaceholderText('0.0'), '2.5');
    await fireEvent.click(screen.getByRole('button', { name: 'Send' }));

    await waitFor(() => expect(warpnetService.sendFunds).toHaveBeenCalledWith(
      'TMFCti1AJ7VYQ6QDetHHZu8AkfzMd3P5R6', '2500000', 'TRX',
    ));
  });

  it('refuses an amount the chosen asset cannot cover', async () => {
    warpnetService.getWalletContacts.mockResolvedValue([
      { user_id: 'peer-1', username: 'Vadim', address: 'TMFCti1AJ7VYQ6QDetHHZu8AkfzMd3P5R6' },
    ]);
    renderWallet();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Send' }).disabled).toBe(false));

    await fireEvent.click(screen.getByRole('combobox'));
    await fireEvent.click(screen.getByRole('option', { name: /Vadim/ }));
    await fireEvent.update(screen.getByPlaceholderText('0.0'), '999');
    await fireEvent.click(screen.getByRole('button', { name: 'Send' }));

    await waitFor(() => expect(screen.getByText('That is more than this address holds in USDT.')).toBeTruthy());
    expect(warpnetService.sendFunds).not.toHaveBeenCalled();
  });

  it('shows TRX and USDT in one history, newest first', async () => {
    warpnetService.getWalletHistory.mockImplementation(async (_limit, asset) =>
      asset === 'TRX'
        ? [{ tx: 'trx1', asset: 'TRX', from: 'TFaucet', to: wallet.address, value: '1000000000', timestamp: 200, incoming: true }]
        : [{ tx: 'usdt1', asset: 'USDT', from: 'TSome', to: wallet.address, value: '2000000', timestamp: 100, incoming: true }],
    );
    renderWallet();
    await waitFor(() => expect(screen.getByText(line(/^\+1000 TRX$/))).toBeTruthy());
    expect(screen.getByText(line(/^\+2 USDT$/))).toBeTruthy();

    const rows = screen.getAllByText(line(/USDT$|TRX$/)).map((el) => el.textContent.replace(/\s+/g, ' ').trim());
    expect(rows.indexOf('+1000 TRX')).toBeLessThan(rows.indexOf('+2 USDT'));
  });

  it('dates every transfer', async () => {
    const at = Date.UTC(2026, 9, 1, 15, 55);
    warpnetService.getWalletHistory.mockImplementation(async (_limit, asset) =>
      asset === 'TRX'
        ? []
        : [{ tx: 'usdt1', asset: 'USDT', from: 'TSome', to: wallet.address, value: '2000000', timestamp: at, incoming: true }],
    );
    renderWallet();
    const when = new Date(at).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
    expect(await screen.findByText(when)).toBeTruthy();
    expect(when).toMatch(/2026/);
  });

  it('hides tiny incoming and zero-value transfers until asked, and warns when they are shown', async () => {
    warpnetService.getWalletHistory.mockImplementation(async (_limit, asset) =>
      asset === 'TRX'
        ? [
            { tx: 'trxdust', asset: 'TRX', from: 'TPoison', to: wallet.address, value: '6', timestamp: 500, incoming: true },
            { tx: 'trxreal', asset: 'TRX', from: 'TFaucet', to: wallet.address, value: '1000000', timestamp: 100, incoming: true },
          ]
        : [
            { tx: 'usdtdust', asset: 'USDT', from: 'TPoison', to: wallet.address, value: '99999', timestamp: 400, incoming: true },
            { tx: 'usdtzero', asset: 'USDT', from: wallet.address, to: 'TPoison', value: '0', timestamp: 300, incoming: false },
            { tx: 'usdtreal', asset: 'USDT', from: 'TSome', to: wallet.address, value: '100000', timestamp: 200, incoming: true },
          ],
    );
    renderWallet();
    await waitFor(() => expect(screen.getByText(line(/^\+0\.1 USDT$/))).toBeTruthy());
    expect(screen.getByText(line(/^\+1 TRX$/))).toBeTruthy();
    expect(screen.queryByText(line(/^\+0\.000006 TRX$/))).toBeNull();
    expect(screen.queryByText(line(/^\+0\.099999 USDT$/))).toBeNull();
    expect(screen.queryByText(line(/^−0 USDT$/))).toBeNull();
    expect(screen.queryByText(/never from this list/)).toBeNull();
    expect(screen.getByText(line(/^3 tiny transfers hidden\. Show$/))).toBeTruthy();

    await fireEvent.click(screen.getByRole('button', { name: 'Show' }));
    expect(screen.getByText(line(/^\+0\.000006 TRX$/))).toBeTruthy();
    expect(screen.getByText(line(/^\+0\.099999 USDT$/))).toBeTruthy();
    expect(screen.getByText(line(/^−0 USDT$/))).toBeTruthy();
    expect(screen.getByText(/never from this list/)).toBeTruthy();

    await fireEvent.click(screen.getByRole('button', { name: 'Hide' }));
    expect(screen.queryByText(line(/^\+0\.000006 TRX$/))).toBeNull();
  });

  it('keeps small payments the owner sent', async () => {
    warpnetService.getWalletHistory.mockImplementation(async (_limit, asset) =>
      asset === 'TRX'
        ? [{ tx: 'trxout', asset: 'TRX', from: wallet.address, to: 'TFriend', value: '1', timestamp: 200, incoming: false }]
        : [],
    );
    renderWallet();
    await waitFor(() => expect(screen.getByText(line(/^−0\.000001 TRX$/))).toBeTruthy());
    expect(screen.queryByText(/tiny transfer/)).toBeNull();
  });

  it('does not let a flood of dust push real transfers off the list', async () => {
    const dust = Array.from({ length: 25 }, (_, i) => (
      { tx: 'dust' + i, asset: 'USDT', from: 'TPoison', to: wallet.address, value: '1', timestamp: 1000 + i, incoming: true }
    ));
    warpnetService.getWalletHistory.mockImplementation(async (_limit, asset) =>
      asset === 'TRX'
        ? [{ tx: 'trxreal', asset: 'TRX', from: 'TFaucet', to: wallet.address, value: '5000000', timestamp: 10, incoming: true }]
        : dust,
    );
    renderWallet();
    await waitFor(() => expect(screen.getByText(line(/^\+5 TRX$/))).toBeTruthy());
    expect(screen.getByText(line(/^25 tiny transfers hidden\. Show$/))).toBeTruthy();
  });

  it('says so when neither history answers', async () => {
    warpnetService.getWalletHistory.mockRejectedValue(new Error('node unreachable'));
    renderWallet();
    await waitFor(() => expect(screen.getByText('Could not read the transfer history.')).toBeTruthy());
  });

  it('clears every section loader once the calls answer', async () => {
    renderWallet();
    await waitFor(() => expect(screen.queryAllByTestId('loader').length).toBe(0));
    expect(screen.getByText(line(/^50 USDT$/))).toBeTruthy();
    expect(screen.getByText('No transfers yet.')).toBeTruthy();
  });

  describe('stake', () => {
    const staked = (extra) => ({ ...wallet, staked: '500000000', unstaking: [], ...extra });
    const stakeInput = () => screen.getByLabelText('TRX to deposit or withdraw');

    it('shows the stake and every part being unstaked with its date', async () => {
      const soon = Date.now() + 86400000;
      warpnetService.getWallet.mockResolvedValue(staked({
        unstaking: [{ amount: '70000000', available_at: soon }, { amount: '30000000', available_at: Date.now() - 1000 }],
      }));
      renderWallet();

      expect(await screen.findByText(line(/^500 TRX on deposit$/))).toBeTruthy();
      expect(screen.getByText('70 TRX')).toBeTruthy();
      expect(screen.getByText(/^available /)).toBeTruthy();
      expect(screen.getByText('ready to take back')).toBeTruthy();
      expect(screen.getByRole('button', { name: /Take back 30 TRX/ })).toBeTruthy();
    });

    it('offers no take-back while every part still waits', async () => {
      warpnetService.getWallet.mockResolvedValue(staked({ unstaking: [{ amount: '70000000', available_at: Date.now() + 86400000 }] }));
      renderWallet();

      await screen.findByText('70 TRX');
      expect(screen.queryByRole('button', { name: /Take back/ })).toBeNull();
    });

    it('stakes the amount in sun and reports the transaction', async () => {
      warpnetService.stakeTrx.mockResolvedValue({ tx: 'tx-stake' });
      renderWallet();
      await screen.findByText(line(/TRX on deposit$/));

      await fireEvent.update(stakeInput(), '12.5');
      await fireEvent.click(screen.getByRole('button', { name: 'Deposit' }));

      await waitFor(() => expect(warpnetService.stakeTrx).toHaveBeenCalledWith('12500000'));
      expect((await screen.findByRole('link', { name: 'View the payment' })).getAttribute('href')).toContain('tx-stake');
    });

    it('refuses a stake under 1 TRX, above the balance or into the fee reserve before asking the node', async () => {
      renderWallet();
      await screen.findByText(line(/TRX on deposit$/));

      await fireEvent.update(stakeInput(), '0.5');
      await fireEvent.click(screen.getByRole('button', { name: 'Deposit' }));
      expect(await screen.findByText('Deposit at least 1 TRX.')).toBeTruthy();

      await fireEvent.update(stakeInput(), '101');
      await fireEvent.click(screen.getByRole('button', { name: 'Deposit' }));
      expect(await screen.findByText('That is more TRX than this address holds.')).toBeTruthy();

      await fireEvent.update(stakeInput(), '95');
      await fireEvent.click(screen.getByRole('button', { name: 'Deposit' }));
      expect(await screen.findByText(/Keep at least 10 TRX outside the deposit/)).toBeTruthy();
      expect(warpnetService.stakeTrx).not.toHaveBeenCalled();
    });

    it('unstakes no more than is staked, only once confirmed, and shows the node\'s refusal', async () => {
      warpnetService.getWallet.mockResolvedValue(staked());
      warpnetService.unstakeTrx.mockRejectedValue(new Error('wallet: insufficient balance: 0 sun staked for energy'));
      renderWallet();
      await screen.findByText(line(/^500 TRX on deposit$/));

      await fireEvent.update(stakeInput(), '501');
      await fireEvent.click(screen.getByRole('button', { name: 'Withdraw' }));
      expect(await screen.findByText('That is more TRX than your deposit holds.')).toBeTruthy();
      expect(warpnetService.unstakeTrx).not.toHaveBeenCalled();

      await fireEvent.update(stakeInput(), '100');
      await fireEvent.click(screen.getByRole('button', { name: 'Withdraw' }));
      expect(await screen.findByText('Withdraw from the deposit?')).toBeTruthy();
      expect(warpnetService.unstakeTrx).not.toHaveBeenCalled();
      const buttons = screen.getAllByRole('button', { name: 'Withdraw' });
      await fireEvent.click(buttons[buttons.length - 1]);
      await waitFor(() => expect(warpnetService.unstakeTrx).toHaveBeenCalledWith('100000000'));
      expect(await screen.findByText(/0 sun staked for energy/)).toBeTruthy();
    });

    it('takes back what finished unstaking', async () => {
      warpnetService.getWallet.mockResolvedValue(staked({ unstaking: [{ amount: '30000000', available_at: Date.now() - 1000 }] }));
      warpnetService.withdrawTrx.mockResolvedValue({ tx: 'tx-withdraw' });
      renderWallet();

      await fireEvent.click(await screen.findByRole('button', { name: /Take back 30 TRX/ }));
      expect((await screen.findByRole('link', { name: 'View the payment' })).getAttribute('href')).toContain('tx-withdraw');
    });

    it('cannot unstake an empty stake', async () => {
      renderWallet();
      await screen.findByText(line(/^0 TRX on deposit$/));
      expect(screen.getByRole('button', { name: 'Withdraw' }).disabled).toBe(true);
    });
  });
});