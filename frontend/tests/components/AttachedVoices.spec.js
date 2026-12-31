import { describe, it, expect, beforeEach, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getVoices: vi.fn(), isVoiceDeleted: vi.fn(), getVoiceStatus: vi.fn(), getOwnerProfile: () => ({ user_id: 'me' }),
  },
}));
vi.mock('@/lib/toast', () => ({ toast: { error: vi.fn(), info: vi.fn() } }));
vi.mock('@/lib/player', async (original) => ({ ...(await original()), playVoice: vi.fn() }));

import { warpnetService } from '@/service/service';
import { playVoice } from '@/lib/player';
import { attachedVoices, textWithoutNames } from '@/lib/attached-voices';
import AttachedVoices from '@/components/AttachedVoices.vue';
import VoiceAttachButton from '@/components/VoiceAttachButton.vue';
import VoiceStatus from '@/components/VoiceStatus.vue';

const voice = (id, more = {}) => ({ id, user_id: 'friend', speaker: 'Анна', title: `title ${id}`, audio_key: id, duration_ms: 1000, ...more });

beforeEach(() => {
  vi.clearAllMocks();
  warpnetService.isVoiceDeleted.mockResolvedValue(false);
});

describe('attached voices', () => {
  it('hides the names the node put instead of an empty text', () => {
    const voices = [voice('1'), voice('2', { speaker: '' })];
    expect(textWithoutNames({ text: 'Анна — title 1\ntitle 2', voices })).toBe('');
    expect(textWithoutNames({ text: 'Анна — title 1', voices })).toBe('');
    expect(textWithoutNames({ text: 'С днём рождения!', voices })).toBe('С днём рождения!');
    expect(textWithoutNames({ text: 'Анна — title 1' })).toBe('Анна — title 1');
  });

  it('takes ten well-formed voices of the author', () => {
    const voices = [{ id: 'x' }, ...Array.from({ length: 12 }, (_, i) => voice(String(i), { user_id: 'liar' }))];
    const shown = attachedVoices({ user_id: 'friend', voices });
    expect(shown).toHaveLength(10);
    expect(shown.every((v) => v.user_id === 'friend')).toBe(true);
  });

  it('plays them in a row and marks a deleted one', async () => {
    warpnetService.isVoiceDeleted.mockImplementation(async (v) => v.id === '2');
    render(AttachedVoices, { props: { voices: [voice('1'), voice('2'), voice('3')], listId: 'tweet:t' } });
    expect(await screen.findByText('The voice message was deleted')).toBeTruthy();
    await fireEvent.click(screen.getByLabelText('Play Анна — title 1'));
    expect(playVoice.mock.calls[0][1].voices.map((v) => v.id)).toEqual(['1', '3']);
  });
});

describe('attaching', () => {
  const own = Array.from({ length: 12 }, (_, i) => voice(String(i), { user_id: 'me', is_copying: i === 11 }));
  beforeEach(() => warpnetService.getVoices.mockResolvedValue({ voices: own, total: 12, hasMore: false }));

  it('lets choose ten ready voices and not the eleventh', async () => {
    const view = render(VoiceAttachButton, { props: { modelValue: [] } });
    await fireEvent.click(screen.getByLabelText('Attach voice messages'));
    await waitFor(() => expect(screen.getAllByRole('checkbox')).toHaveLength(11));
    const boxes = screen.getAllByRole('checkbox');
    for (const box of boxes.slice(0, 10)) await fireEvent.click(box);
    expect(screen.getByText('Chosen: 10 of 10')).toBeTruthy();
    expect(boxes[10].disabled).toBe(true);
    await fireEvent.click(screen.getByText('Attach'));
    expect(view.emitted()['update:modelValue'][0][0]).toHaveLength(10);
  });

  it('is off with a reason', () => {
    render(VoiceAttachButton, { props: { modelValue: [], blockedReason: 'paid' } });
    expect(screen.getByLabelText('Attach voice messages').disabled).toBe(true);
    expect(screen.getByTitle('paid')).toBeTruthy();
  });
});

describe('voice status', () => {
  it('shows what the user listens to and lets play it', async () => {
    warpnetService.getVoiceStatus.mockResolvedValue(voice('7', { user_id: 'third' }));
    render(VoiceStatus, { props: { userId: 'friend' } });
    await fireEvent.click(await screen.findByLabelText('Play Анна — title 7'));
    expect(playVoice.mock.calls[0][0].id).toBe('7');
  });

  it('is empty when nothing plays', async () => {
    warpnetService.getVoiceStatus.mockResolvedValue(null);
    render(VoiceStatus, { props: { userId: 'friend' } });
    await waitFor(() => expect(warpnetService.getVoiceStatus).toHaveBeenCalled());
    expect(screen.queryByTestId('voice-status')).toBeNull();
  });
});
