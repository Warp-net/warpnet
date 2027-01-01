import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';

vi.mock('@/service/service', () => ({ warpnetService: { getVoiceSound: vi.fn() } }));
vi.mock('@/lib/voice/cache', () => ({ voiceCache: { read: vi.fn(), write: vi.fn() } }));

import { warpnetService } from '@/service/service';
import { voiceCache } from '@/lib/voice/cache';
import { VoiceSound } from '@/lib/voice/sound';
import { groupVoices, nameFromFile } from '@/lib/voice/groups';

const voice = { id: 'v', user_id: 'u', audio_key: 'k' };
const whole = Uint8Array.from({ length: 10 }, (_, i) => i);
const serve = ({ offset }) => Promise.resolve({ size: 10, data: whole.slice(offset, offset + 4) });
const joined = (sound) => sound.parts.flatMap((p) => [...p]);

beforeEach(() => {
  vi.useFakeTimers();
  vi.spyOn(console, 'warn').mockImplementation(() => {});
  warpnetService.getVoiceSound.mockReset().mockImplementation(serve);
  voiceCache.read.mockReset().mockResolvedValue(null);
  voiceCache.write.mockReset().mockResolvedValue();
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
      if (++asked === 3) return Promise.reject(new Error('voices: audio was replaced, start over'));
      return serve(q);
    });
    const sound = new VoiceSound(voice);
    await vi.advanceTimersByTimeAsync(0);
    expect(sound.version).toBe(1);
    expect(joined(sound)).toEqual([...whole]);
  });

  it('keeps a listened voice and plays it without the network', async () => {
    new VoiceSound(voice);
    await vi.advanceTimersByTimeAsync(0);
    const [key, parts] = voiceCache.write.mock.calls[0];
    expect([key, parts.flatMap((p) => [...p])]).toEqual(['k', [...whole]]);

    voiceCache.read.mockResolvedValue(whole);
    warpnetService.getVoiceSound.mockClear();
    const again = new VoiceSound(voice);
    await vi.advanceTimersByTimeAsync(0);
    expect(again.isWhole).toBe(true);
    expect(joined(again)).toEqual([...whole]);
    expect(warpnetService.getVoiceSound).not.toHaveBeenCalled();
  });

  it('keeps own voices too, a repeated list must not depend on the node', async () => {
    voiceCache.read.mockResolvedValue(new Uint8Array([1, 2]));
    const sound = new VoiceSound({ ...voice, user_id: 'me' });
    await vi.advanceTimersByTimeAsync(0);
    expect(sound.isWhole).toBe(true);
    expect(warpnetService.getVoiceSound).not.toHaveBeenCalled();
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
