import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { render, screen } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: { searchVoices: vi.fn(), getOwnerProfile: () => ({ user_id: 'me' }) },
}));
vi.mock('@/lib/toast', () => ({ toast: { error: vi.fn() } }));

import { warpnetService } from '@/service/service';
import VoiceResults from '@/components/VoiceResults.vue';
import SearchBar from '@/components/SearchBar.vue';
import { fireEvent } from '@testing-library/vue';

const voice = (id, user_id, more = {}) => ({ id, user_id, speaker: 'Анна', title: `title ${id}`, audio_key: id, duration_ms: 1000, ...more });
const tick = (ms) => vi.advanceTimersByTimeAsync(ms);
const asked = (isNetwork) => warpnetService.searchVoices.mock.calls.map(([q]) => q).filter((q) => q.isNetwork === isNetwork).map((q) => q.query);

beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  warpnetService.searchVoices.mockImplementation(async ({ isNetwork }) => ({
    near: [voice('1', 'me')], network: isNetwork ? [voice('2', 'far', { holders: 14 })] : [], isLimited: false,
  }));
});
afterEach(() => vi.useRealTimers());

describe('voice results', () => {
  it('shows the near ones at once and the network ones after a pause', async () => {
    render(VoiceResults, { props: { query: 'маяк' } });
    await tick(0);
    expect(screen.getByText('Yours and your friends’')).toBeTruthy();
    expect(asked(true)).toEqual([]);
    await tick(400);
    expect(asked(true)).toEqual(['маяк']);
    expect(screen.getByText('In the Warpnet network')).toBeTruthy();
    expect(screen.getByText('At 14 people')).toBeTruthy();
  });

  it('asks the network only once for a fast typing and never for two letters', async () => {
    const { rerender } = render(VoiceResults, { props: { query: 'ма' } });
    await tick(1000);
    for (const query of ['мая', 'маяк', 'маяк н']) {
      await rerender({ query });
      await tick(100);
    }
    await tick(1000);
    expect(asked(true)).toEqual(['маяк н']);
  });

  it('repeats the search when its limit is over', async () => {
    warpnetService.searchVoices.mockResolvedValue({ near: [], network: [], isLimited: true });
    render(VoiceResults, { props: { query: 'маяк' } });
    await tick(500);
    expect(screen.getByText(/^Too many searches/)).toBeTruthy();
    warpnetService.searchVoices.mockResolvedValue({ near: [], network: [], isLimited: false });
    await tick(6000);
    expect(screen.getByText('Nothing found')).toBeTruthy();
  });
});

describe('search bar', () => {
  it('leads to the voices from the voices tab', async () => {
    const push = vi.fn();
    render(SearchBar, { props: { isForVoices: true }, global: { mocks: { $router: { push } } } });
    const field = screen.getByPlaceholderText('Search voices');
    await fireEvent.update(field, 'маяк');
    await fireEvent.keyUp(field, { key: 'Enter' });
    expect(push).toHaveBeenCalledWith({ name: 'Search', query: { q: 'маяк', m: 'Voices' } });
  });
});
