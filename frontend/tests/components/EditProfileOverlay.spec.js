import { describe, it, expect, beforeAll, afterAll, beforeEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getOwnerProfile: vi.fn(),
    setOwnerProfile: vi.fn(),
    getProfile: vi.fn(),
    getImage: vi.fn(),
    uploadImage: vi.fn(),
    editMyProfile: vi.fn(),
    checkLinkedAccount: vi.fn(),
  },
}));

import EditProfileOverlay from '@/components/EditProfileOverlay.vue';
import { warpnetService } from '@/service/service';

let logSpy, errSpy;
beforeAll(() => {
  logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
  errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
});
afterAll(() => {
  logSpy.mockRestore();
  errSpy.mockRestore();
});

const renderOverlay = () =>
  render(EditProfileOverlay, {
    props: { showEditProfileModal: true },
    global: { stubs: { ConfirmDialog: true } },
  });

beforeEach(() => {
  vi.clearAllMocks();
  warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'alice', username: 'Alice' });
  warpnetService.getProfile.mockResolvedValue({ id: 'alice', username: 'Alice' });
  warpnetService.getImage.mockResolvedValue('');
  warpnetService.uploadImage.mockResolvedValue('');
  warpnetService.editMyProfile.mockImplementation((p) => Promise.resolve({ ...p, user_id: 'alice' }));
});

describe('EditProfileOverlay linked accounts', () => {
  it('shows the code, then tells the emoji are not in the bio yet, then confirms', async () => {
    warpnetService.checkLinkedAccount
      .mockResolvedValueOnce({ emoji: '🌸🍒', is_verified: false })
      .mockResolvedValueOnce({ emoji: '🌸🍒', is_verified: false })
      .mockResolvedValueOnce({ emoji: '🌸🍒', is_verified: true });
    renderOverlay();

    const input = await screen.findByLabelText('Boosty');
    await fireEvent.update(input, 'jane');
    await fireEvent.click(screen.getByRole('button', { name: 'Check' }));

    expect(await screen.findByText('🌸🍒')).toBeInTheDocument();
    expect(warpnetService.checkLinkedAccount).toHaveBeenCalledWith('alice', 'boosty', 'jane');
    expect(screen.queryByText(/not in the Boosty name or bio/)).toBeNull();

    await fireEvent.click(screen.getByRole('button', { name: 'Check' }));
    expect(await screen.findByText('The emoji are not in the Boosty name or bio yet.')).toBeInTheDocument();

    await fireEvent.click(screen.getByRole('button', { name: 'Check' }));
    expect(await screen.findByRole('img', { name: 'Confirmed' })).toBeInTheDocument();
    expect(screen.queryByText('🌸🍒')).toBeNull();
  });

  it('names a missing account', async () => {
    warpnetService.checkLinkedAccount.mockRejectedValue(new Error('get user linked: linked account: account not found'));
    renderOverlay();

    await fireEvent.update(await screen.findByLabelText('Fansly'), 'nobody');
    await fireEvent.click(screen.getByRole('button', { name: 'Check' }));

    expect(await screen.findByText('There is no such account on Fansly.')).toBeInTheDocument();
  });

  it('asks for a public Telegram channel', async () => {
    warpnetService.checkLinkedAccount.mockRejectedValue(new Error('get user linked: linked account: account not found'));
    renderOverlay();

    const input = await screen.findByLabelText('Telegram');
    expect(input.getAttribute('placeholder')).toBe('Public channel on Telegram');
    await fireEvent.update(input, 'someone');
    await fireEvent.click(screen.getByRole('button', { name: 'Check' }));

    expect(await screen.findByText('There is no such public channel on Telegram.')).toBeInTheDocument();
    expect(warpnetService.checkLinkedAccount).toHaveBeenCalledWith('alice', 'telegram', 'someone');
  });

  it('loads saved accounts and saves the filled ones', async () => {
    warpnetService.getProfile.mockResolvedValue({
      id: 'alice',
      username: 'Alice',
      linked_accounts: [{ platform: 'fansly', username: 'alicef' }],
    });
    warpnetService.checkLinkedAccount.mockResolvedValue({ emoji: '🍒', is_verified: true });
    renderOverlay();

    await waitFor(() => expect(screen.getByLabelText('Fansly').value).toBe('alicef'));
    expect(await screen.findByRole('img', { name: 'Confirmed' })).toBeInTheDocument();
    await fireEvent.update(screen.getByLabelText('Boosty'), 'alice');
    await fireEvent.click(screen.getByRole('button', { name: /save/i }));

    await waitFor(() => expect(warpnetService.editMyProfile).toHaveBeenCalled());
    expect(warpnetService.editMyProfile.mock.calls[0][0].linked_accounts).toEqual([
      { platform: 'boosty', username: 'alice' },
      { platform: 'fansly', username: 'alicef' },
    ]);
  });
});
