import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';

vi.mock('@/service/service', () => ({ warpnetService: { getVoiceSound: vi.fn() } }));

import { warpnetService } from '@/service/service';
import { VoiceSound } from '@/lib/voice-sound';
import { groupVoices, nameFromFile } from '@/lib/voice-groups';

const voice = { id: 'v', user_id: 'u', audio_key: 'k' };
const whole = Uint8Array.from({ length: 10 }, (_, i) => i);
const serve = ({ offset }) => Promise.resolve({ size: 10, data: whole.slice(offset, offset + 4) });
const joined = (sound) => sound.parts.flatMap((p) => [...p]);

beforeEach(() => {
  vi.useFakeTimers();
  vi.spyOn(console, 'warn').mockImplementation(() => {});
  warpnetService.getVoiceSound.mockReset().mockImplementation(serve);
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('voice sound', () => {
  it('asks for the sound part by part from where it stopped', async () => {
    const sound = new VoiceSound(voice);
    await vi.advanceTimersByTimeAsync(0);
    expect(warpnetService.getVoiceSound.mock.calls.map(([q]) => q.offset)).toEqual([0, 4, 8]);
    expect(sound.isWhole).toBe(true);
    expect(joined(sound)).toEqual([...whole]);
  });

  it('continues from the same place after a break', async () => {
    let isBroken = false;
    warpnetService.getVoiceSound.mockImplementation((q) => {
      if (q.offset === 4 && !isBroken) { isBroken = true; return Promise.reject(new Error('offline')); }
      return serve(q);
    });
    const sound = new VoiceSound(voice);
    await vi.advanceTimersByTimeAsync(0);
    expect(sound.failingSince).toBeGreaterThan(0);
    await vi.advanceTimersByTimeAsync(2000);
    expect(warpnetService.getVoiceSound.mock.calls.map(([q]) => q.offset)).toEqual([0, 4, 4, 8]);
    expect(sound.failingSince).toBe(0);
    expect(joined(sound)).toEqual([...whole]);
  });

  it('starts over when the sound turned out to be replaced', async () => {
    let asked = 0;
    warpnetService.getVoiceSound.mockImplementation((q) => {
      if (++asked === 3) return Promise.reject(new Error('voices: the sound was replaced, start over'));
      return serve(q);
    });
    const sound = new VoiceSound(voice);
    await vi.advanceTimersByTimeAsync(0);
    expect(sound.version).toBe(1);
    expect(joined(sound)).toEqual([...whole]);
  });

  it('stops asking once closed', async () => {
    warpnetService.getVoiceSound.mockRejectedValue(new Error('offline'));
    const sound = new VoiceSound(voice);
    await vi.advanceTimersByTimeAsync(5000);
    const asked = warpnetService.getVoiceSound.mock.calls.length;
    sound.close();
    await vi.advanceTimersByTimeAsync(20_000);
    expect(warpnetService.getVoiceSound).toHaveBeenCalledTimes(asked);
  });
});

describe('voice names and groups', () => {
  it('splits a file name by the first dash with spaces', () => {
    expect(nameFromFile('Анна - Как доехать.mp3')).toEqual({ speaker: 'Анна', title: 'Как доехать' });
    expect(nameFromFile('A – B - C.MP3')).toEqual({ speaker: 'A', title: 'B - C' });
    expect(nameFromFile('Санкт-Петербург.mp3')).toEqual({ speaker: '', title: 'Санкт-Петербург' });
    expect(nameFromFile('поздравление_с_новым_годом.mp3')).toEqual({ speaker: '', title: 'поздравление с новым годом' });
  });

  it('groups by author and then by album, ignoring case', () => {
    const groups = groupVoices([
      { id: 1, speaker: 'Анна', album: 'Сказки' }, { id: 2, speaker: 'анна', album: 'сказки' }, { id: 3, speaker: 'Анна' },
      { id: 4, speaker: 'Борис', album: 'Сказки' }, { id: 5, speaker: '' },
    ]);
    expect(groups.map((g) => [g.name, g.albums.map((a) => [a.name, a.voices.map((v) => v.id)])])).toEqual([
      ['Анна', [['Сказки', [1, 2]], ['', [3]]]],
      ['Борис', [['Сказки', [4]]]],
      ['', [['', [5]]]],
    ]);
  });
});
