import { describe, it, expect, beforeEach, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getVoices: vi.fn(), uploadVoice: vi.fn(), editVoice: vi.fn(), moveVoice: vi.fn(), deleteVoice: vi.fn(), copyVoice: vi.fn(),
    renameAlbum: vi.fn(), deleteAlbum: vi.fn(), getVoiceUpdates: vi.fn(),
    getProfile: vi.fn(async () => ({ username: 'Марта' })),
    getOwnerProfile: () => ({ user_id: 'me' }),
  },
}));
vi.mock('@/lib/toast', () => ({ toast: { error: vi.fn(), info: vi.fn(), success: vi.fn() } }));
vi.mock('@/lib/player', async (original) => ({ ...(await original()), playVoice: vi.fn() }));

import { warpnetService } from '@/service/service';
import { playVoice } from '@/lib/player';
import { toast } from '@/lib/toast';
import { resetCopies } from '@/lib/voice-copies';
import VoicesTab from '@/components/VoicesTab.vue';

const voice = (id, speaker, more = {}) => ({ id, user_id: 'me', speaker, title: `title ${id}`, duration_ms: 61000, audio_key: id, ...more });
let stored;

const show = async (props = {}) => {
  const view = render(VoicesTab, {
    props: { userId: 'me', isSelf: true, ...props },
    global: { stubs: { RouterLink: { template: '<a><slot /></a>' } }, mocks: { $filters: { timeago: String } } },
  });
  await waitFor(() => expect(warpnetService.getVoices).toHaveBeenCalled());
  await new Promise((resolve) => setTimeout(resolve));
  return view;
};
const titles = () => screen.queryAllByText(/^title/).map((el) => el.textContent.trim());

beforeEach(() => {
  vi.clearAllMocks();
  resetCopies();
  warpnetService.getProfile.mockImplementation(async () => ({ username: 'Марта' }));
  stored = [voice('1', 'Анна'), voice('2', 'Анна'), voice('3', 'Борис'), voice('4', '')];
  warpnetService.getVoices.mockImplementation(async ({ offset = 0 }) => ({
    voices: stored.slice(offset, offset + 50), total: stored.length, hasMore: offset + 50 < stored.length,
  }));
});

describe('voices tab', () => {
  it('shows voices under their authors and the nameless ones last', async () => {
    await show();
    expect(screen.getAllByRole('heading', { level: 2 }).map((el) => el.textContent)).toEqual(['Анна', 'Борис', 'No author']);
    expect(titles()).toEqual(['title 1', 'title 2', 'title 3', 'title 4']);
    expect(screen.queryByText('No album')).toBeNull();
  });

  it('plays the whole tab from a row and one author from the heading', async () => {
    await show();
    await fireEvent.click(screen.getByLabelText('Play Борис — title 3'));
    expect(playVoice.mock.calls[0][1].voices).toHaveLength(4);
    await fireEvent.click(screen.getByLabelText('Play all: Анна'));
    expect(playVoice.mock.calls[1][0].id).toBe('1');
    expect(playVoice.mock.calls[1][1].voices.map((v) => v.id)).toEqual(['1', '2']);
    expect(playVoice.mock.calls[1][1].loadMore).toBeNull();
  });

  it('loads the rest of an author cut by the page', async () => {
    stored = [...Array(70)].map((_, i) => voice(String(i), i < 60 ? 'Анна' : 'Борис'));
    await show();
    await fireEvent.click(screen.getByLabelText('Play all: Анна'));
    const { voices, loadMore } = playVoice.mock.calls[0][1];
    expect(voices).toHaveLength(50);
    const page = await loadMore(50);
    expect(page.voices).toHaveLength(10);
    expect(page.hasMore).toBe(false);
  });

  it('moves a voice only inside its group', async () => {
    await show();
    const grips = screen.getAllByLabelText(/^Move the voice message/);
    await fireEvent.keyDown(grips[1], { key: 'ArrowUp' });
    await waitFor(() => expect(warpnetService.moveVoice).toHaveBeenCalledWith({ voiceId: '2', beforeId: '1' }));
    expect(titles().slice(0, 2)).toEqual(['title 2', 'title 1']);
    await fireEvent.keyDown(screen.getAllByLabelText(/^Move the voice message/)[1], { key: 'ArrowDown' });
    expect(warpnetService.moveVoice).toHaveBeenCalledTimes(1);
  });

  it('puts the order back when the node refuses it', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    warpnetService.moveVoice.mockRejectedValue(new Error('no'));
    await show();
    await fireEvent.keyDown(screen.getAllByLabelText(/^Move the voice message/)[0], { key: 'ArrowDown' });
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('no'));
    expect(titles().slice(0, 2)).toEqual(['title 1', 'title 2']);
  });

  it('deletes after a confirmation', async () => {
    await show();
    await fireEvent.click(screen.getAllByLabelText('Delete the voice message')[0]);
    await fireEvent.click(await screen.findByText('Delete'));
    await waitFor(() => expect(warpnetService.deleteVoice).toHaveBeenCalledWith('1'));
    await waitFor(() => expect(titles()).toHaveLength(3));
  });

  it('hides owner controls from guests', async () => {
    await show({ userId: 'friend', isSelf: false });
    expect(screen.queryByText('Upload mp3')).toBeNull();
    expect(screen.queryAllByLabelText('Edit the voice message')).toHaveLength(0);
  });
});

describe('albums', () => {
  beforeEach(() => { stored = [voice('1', 'Анна', { album: 'Сказки' }), voice('2', 'Анна'), voice('3', 'Борис', { album: 'Сказки' })]; });

  it('groups by album inside an author', async () => {
    await show();
    expect(screen.getAllByRole('heading', { level: 3 }).map((el) => el.textContent)).toEqual(['Сказки', 'No album', 'Сказки']);
    await fireEvent.click(screen.getAllByLabelText('Play all: Сказки')[1]);
    expect(playVoice.mock.calls[0][1].voices.map((v) => v.id)).toEqual(['3']);
  });

  it('renames and deletes an album as a whole', async () => {
    await show();
    await fireEvent.click(screen.getAllByLabelText('Edit album Сказки')[0]);
    await fireEvent.update(screen.getByLabelText('Album name'), 'На ночь');
    await fireEvent.click(screen.getByText('Save'));
    await waitFor(() => expect(warpnetService.renameAlbum).toHaveBeenCalledWith({ speaker: 'Анна', album: 'Сказки', title: 'На ночь' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    await fireEvent.click(screen.getAllByLabelText('Edit album Сказки')[1]);
    await fireEvent.click(screen.getByText('Delete album'));
    await waitFor(() => expect(warpnetService.deleteAlbum).toHaveBeenCalledWith({ speaker: 'Борис', album: 'Сказки' }));
  });
});

describe('friends’ updates', () => {
  it('groups what each friend added at once', async () => {
    const from = (id, user, at) => ({ ...voice(id, 'Анна'), user_id: user, created_at: at });
    warpnetService.getVoiceUpdates.mockResolvedValue({
      voices: [from('1', 'marta', '2026-01-02'), from('2', 'marta', '2026-01-02'), from('3', 'ilya', '2026-01-01')], total: 3, hasMore: false,
    });
    warpnetService.getProfile.mockImplementation(async (id) => ({ username: id }));
    const { container } = await show();
    await fireEvent.click(screen.getByText('Friends’ updates'));
    await waitFor(() => expect(container.querySelectorAll('h2')).toHaveLength(2));
    await waitFor(() => expect(container.querySelector('h2').textContent.replace(/\s+/g, ' ')).toContain('marta: 2 voice messages'));
    expect(screen.getAllByLabelText('Add to my voices')).toHaveLength(3);
  });
});

describe('voices of others', () => {
  const guest = { userId: 'friend', isSelf: false };
  beforeEach(() => { stored = stored.map((v) => ({ ...v, user_id: 'friend' })); });

  it('adds a voice: plus, spinner, tick', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    warpnetService.copyVoice.mockResolvedValue({ id: 'own', is_copying: true });
    await show(guest);
    await fireEvent.click(screen.getAllByLabelText('Add to my voices')[0]);
    await waitFor(() => expect(screen.getByLabelText('Being copied to you')).toBeTruthy());
    warpnetService.copyVoice.mockResolvedValue({ id: 'own', is_copying: true, is_waiting: true });
    await vi.advanceTimersByTimeAsync(2100);
    await waitFor(() => expect(screen.getByText('Waiting for Марта to come online')).toBeTruthy());
    warpnetService.copyVoice.mockResolvedValue({ id: 'own' });
    await vi.advanceTimersByTimeAsync(2100);
    await waitFor(() => expect(screen.getByLabelText('Already in your voices')).toBeTruthy());
    const asked = warpnetService.copyVoice.mock.calls.length;
    await vi.advanceTimersByTimeAsync(10_000);
    expect(warpnetService.copyVoice).toHaveBeenCalledTimes(asked);
    vi.useRealTimers();
  });

  it('brings the plus back when adding fails', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    warpnetService.copyVoice.mockRejectedValue(new Error('disk'));
    await show(guest);
    await fireEvent.click(screen.getAllByLabelText('Add to my voices')[0]);
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('disk'));
    expect(screen.getAllByLabelText('Add to my voices')).toHaveLength(4);
  });

  it('says when the user has an old version', async () => {
    warpnetService.getVoices.mockResolvedValue({ voices: [], total: 0, hasMore: false, isUnsupported: true });
    await show(guest);
    expect(await screen.findByText('This user has an old version of Warpnet without voices.')).toBeTruthy();
  });

  it('shows what is still being copied in the own list', async () => {
    stored = [voice('1', 'Анна', { is_copying: true, is_waiting: true, source_user_id: 'friend' })];
    await show();
    expect(await screen.findByText('Waiting for Марта to come online')).toBeTruthy();
  });
});

describe('voice upload', () => {
  const choose = async (name, size = 100) => {
    await fireEvent.click(screen.getByText('Upload mp3'));
    const file = new File(['x'], name, { type: 'audio/mpeg' });
    Object.defineProperty(file, 'size', { value: size });
    await fireEvent.change(screen.getByTestId('voice-file'), { target: { files: [file] } });
    return screen.getByRole('dialog');
  };

  it('fills the names from the file at once and lets correct them', async () => {
    let finish;
    warpnetService.uploadVoice.mockReturnValue(new Promise((resolve) => { finish = resolve; }));
    warpnetService.editVoice.mockImplementation(async (v) => ({ ...voice('9', v.speaker), title: v.title }));
    await show();
    const dialog = within(await choose('Анна - Маяк.mp3'));
    expect(dialog.getByLabelText('Author').value).toBe('Анна');
    expect(dialog.getByLabelText('Title').value).toBe('Маяк');
    expect(dialog.getByText('Save').disabled).toBe(true);
    expect(dialog.getByText('Uploading…')).toBeTruthy();
    await fireEvent.update(dialog.getByLabelText('Title'), 'Маяк ночью');
    await fireEvent.update(dialog.getByLabelText('Album (optional)'), 'Поездки');
    finish({ voice: voice('9', 'Анна', { title: 'Маяк' }), isDuplicate: false });
    await waitFor(() => expect(dialog.getByText('Save').disabled).toBe(false));
    await fireEvent.click(dialog.getByText('Save'));
    await waitFor(() => expect(warpnetService.editVoice).toHaveBeenCalledWith({ id: '9', speaker: 'Анна', title: 'Маяк ночью', album: 'Поездки' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  });

  it('asks for an author but saves without one', async () => {
    warpnetService.uploadVoice.mockResolvedValue({ voice: voice('9', '', { title: 'с новым годом' }), isDuplicate: false });
    warpnetService.editVoice.mockResolvedValue(voice('9', ''));
    await show();
    const dialog = within(await choose('с новым годом.mp3'));
    expect(await dialog.findByText('Enter the author, otherwise the voice message goes to “No author”')).toBeTruthy();
    await fireEvent.click(dialog.getByText('Save'));
    await waitFor(() => expect(warpnetService.editVoice).toHaveBeenCalled());
  });

  it('drops the voice when the form is cancelled', async () => {
    warpnetService.uploadVoice.mockResolvedValue({ voice: voice('9', 'A'), isDuplicate: false });
    await show();
    const dialog = within(await choose('A - B.mp3'));
    await waitFor(() => expect(dialog.getByText('Save').disabled).toBe(false));
    await fireEvent.click(dialog.getByText('Cancel'));
    await waitFor(() => expect(warpnetService.deleteVoice).toHaveBeenCalledWith('9'));
  });

  it('refuses a file over 36 MB', async () => {
    await show();
    await choose('big.mp3', 36 * 1024 * 1024 + 1);
    expect(toast.error).toHaveBeenCalled();
    expect(warpnetService.uploadVoice).not.toHaveBeenCalled();
  });
});
