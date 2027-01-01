import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';

const h = vi.hoisted(() => ({ sounds: [], sources: [], element: null }));

vi.mock('@/lib/toast', () => ({ toast: { error: vi.fn(), info: vi.fn(), success: vi.fn() } }));
vi.mock('@/lib/voice/sound', () => ({
  VoiceSound: class {
    constructor(voice) {
      Object.assign(this, { voice, isWhole: false, isClosed: false, failingSince: 0, progressAt: Date.now() });
      h.sounds.push(this);
    }
    close() { this.isClosed = true; }
  },
}));
vi.mock('@/lib/voice/source', () => ({
  VoiceSource: class {
    constructor(audio, sound) {
      Object.assign(this, { audio, sound, wanted: null, isClosed: false, isStalled: false, seek: vi.fn(), arrive: vi.fn(), open: vi.fn() });
      h.sources.push(this);
    }
    hasSoundAt() { return !this.isStalled; }
    close() { this.isClosed = true; }
  },
}));
vi.stubGlobal('Audio', class extends EventTarget {
  constructor() {
    super();
    h.element = this;
    Object.assign(this, { paused: true, currentTime: 0, ended: false, load: vi.fn(), removeAttribute: vi.fn() });
  }
  async play() { this.paused = false; this.dispatchEvent(new Event('play')); this.dispatchEvent(new Event('playing')); }
  pause() { this.paused = true; this.dispatchEvent(new Event('pause')); }
});

import { toast } from '@/lib/toast';
import {
  formatDuration, forgetVoice, player, playNext, playPrevious, playVoice, relistVoices, setVolume, stopPlayer,
  togglePlay, toggleRepeat, toggleShuffle, updateVoice,
} from '@/lib/voice/player';

const make = (ids) => ids.map((id) => ({ id, audio_key: `key-${id}`, user_id: 'me', title: id, duration_ms: 60000 }));
const voices = make(['a', 'b', 'c']);
const listOf = (items, loadMore = null) => ({ id: 'list', voices: items, loadMore });
const settle = () => vi.advanceTimersByTimeAsync(0);
const end = async () => {
  h.element.ended = true;
  h.element.paused = true;
  h.element.dispatchEvent(new Event('ended'));
  h.element.ended = false;
  await settle();
};
const breakSound = (sound = h.sounds.at(-1)) => { sound.failingSince = Date.now(); };
const start = async (index = 0, list = listOf(voices)) => { playVoice(list.voices[index], list); await settle(); };

beforeEach(async () => {
  vi.useFakeTimers({ now: 1_000_000 });
  stopPlayer();
  while (player.repeat !== 'off') toggleRepeat();
  if (player.isShuffled) await toggleShuffle();
  h.sounds.length = 0;
  h.sources.length = 0;
  vi.clearAllMocks();
});

afterEach(() => vi.useRealTimers());

describe('player order', () => {
  it('plays the list in order and stops after the last voice', async () => {
    await start();
    expect(player.isPlaying).toBe(true);
    await end();
    expect(player.voice.id).toBe('b');
    await end();
    expect(player.voice.id).toBe('c');
    await end();
    expect(player.voice.id).toBe('c');
    expect(player.isPlaying).toBe(false);
  });

  it('loops the whole list or one voice', async () => {
    await start(2);
    toggleRepeat();
    await end();
    expect(player.voice.id).toBe('a');
    toggleRepeat();
    await end();
    expect(player.voice.id).toBe('a');
    expect(h.sources.at(-1).seek).toHaveBeenCalledWith(0);
    expect(player.isPlaying).toBe(true);
  });

  it('plays every shuffled voice once a round and shuffles the next round anew', async () => {
    const many = make([...'abcdefgh']);
    await start(3, listOf(many));
    await toggleShuffle();
    expect(player.voice.id).toBe('d');
    toggleRepeat();
    const rounds = [];
    for (let round = 0; round < 6; round++) {
      const heard = [];
      for (let i = 0; i < many.length; i++) {
        heard.push(player.voice.id);
        await end();
      }
      expect([...heard].sort()).toEqual([...'abcdefgh']);
      if (rounds.length) expect(heard[0]).not.toBe(rounds.at(-1).at(-1));
      rounds.push(heard);
    }
    expect(new Set(rounds.map((r) => r.join(''))).size).toBeGreaterThan(1);
  });

  it('returns to the usual order from the current voice when shuffling is off', async () => {
    await start(1);
    await toggleShuffle();
    expect(player.queue[0].id).toBe('b');
    await toggleShuffle();
    expect(player.queue.map((v) => v.id)).toEqual(['a', 'b', 'c']);
    await end();
    expect(player.voice.id).toBe('c');
  });

  it('loads the rest of a long list by itself', async () => {
    const loadMore = vi.fn(async () => ({ voices: voices.slice(1), hasMore: false }));
    await start(1, listOf(voices.slice(0, 2), loadMore));
    await end();
    expect(loadMore).toHaveBeenCalledWith(2);
    expect(player.voice.id).toBe('c');
    expect(player.loadMore).toBeNull();
  });

  it('goes back to the start first and then to the previous voice', async () => {
    await start(1);
    player.position = 10;
    playPrevious();
    expect(player.voice.id).toBe('b');
    player.position = 1;
    playPrevious();
    expect(player.voice.id).toBe('a');
  });

  it('pauses and resumes on the second click', async () => {
    await start();
    await start();
    expect(player.isPlaying).toBe(false);
    expect(h.element.paused).toBe(true);
    togglePlay();
    await settle();
    expect(h.element.paused).toBe(false);
    expect(h.sources).toHaveLength(1);
  });

  it('follows edits, reordering and deletion', async () => {
    await start();
    updateVoice({ ...voices[0], title: 'new' });
    expect(player.voice.title).toBe('new');
    relistVoices(listOf([voices[0], voices[2], voices[1]]));
    forgetVoice('c');
    await playNext();
    expect(player.voice.id).toBe('b');
    forgetVoice('b');
    expect(player.voice).toBeNull();
    expect(h.element.paused).toBe(true);
  });
});

describe('player loading', () => {
  it('loads only the next voice ahead and only after the current one', async () => {
    await start();
    await vi.advanceTimersByTimeAsync(3000);
    expect(h.sounds).toHaveLength(1);
    h.sounds[0].isWhole = true;
    await vi.advanceTimersByTimeAsync(3000);
    expect(h.sounds.map((s) => s.voice.id)).toEqual(['a', 'b']);
    await end();
    expect(h.sounds).toHaveLength(2);
    expect(h.sources.at(-1).sound).toBe(h.sounds[1]);
  });

  it('loads ahead exactly the voice shuffling will play, across rounds too', async () => {
    await start();
    await toggleShuffle();
    toggleRepeat();
    for (let i = 0; i < 9; i++) {
      h.sources.at(-1).sound.isWhole = true;
      await vi.advanceTimersByTimeAsync(1000);
      const ahead = h.sounds.at(-1);
      await end();
      expect(h.sources.at(-1).sound).toBe(ahead);
      expect(player.voice.id).toBe(ahead.voice.id);
    }
  });

  it('waits for a lost connection and keeps playing the same voice', async () => {
    await start();
    h.sources[0].isStalled = true;
    breakSound();
    await vi.advanceTimersByTimeAsync(20_000);
    expect(player.voice.id).toBe('a');
    h.sounds[0].failingSince = 0;
    h.sounds[0].progressAt = Date.now();
    h.sources[0].isStalled = false;
    await vi.advanceTimersByTimeAsync(20_000);
    expect(player.voice.id).toBe('a');
    expect(player.isPlaying).toBe(true);
  });

  it('gives a voice 30 seconds after its loaded part ends and then plays the next one', async () => {
    await start();
    breakSound();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(player.voice.id).toBe('a');
    h.sources[0].isStalled = true;
    await vi.advanceTimersByTimeAsync(29_000);
    expect(player.voice.id).toBe('a');
    await vi.advanceTimersByTimeAsync(2_000);
    expect(player.voice.id).toBe('b');
    expect(toast.info).toHaveBeenCalledTimes(1);
  });

  it('stops only when the whole list is unavailable', async () => {
    toggleRepeat();
    vi.spyOn(h.element, 'play').mockImplementation(async () => {});
    await start();
    const failAll = setInterval(() => {
      h.sources.at(-1).isStalled = true;
      h.sounds.at(-1).failingSince ||= Date.now();
    }, 100);
    await vi.advanceTimersByTimeAsync(80_000);
    expect(player.isPlaying).toBe(true);
    await vi.advanceTimersByTimeAsync(20_000);
    expect(player.isPlaying).toBe(false);
    expect(h.sources).toHaveLength(3);
    expect(toast.error).toHaveBeenCalledTimes(1);
    clearInterval(failAll);
    vi.restoreAllMocks();
  });

  it('stops on an unavailable voice when it is looped', async () => {
    toggleRepeat();
    toggleRepeat();
    await start();
    h.sources[0].isStalled = true;
    breakSound();
    await vi.advanceTimersByTimeAsync(31_000);
    expect(player.voice.id).toBe('a');
    expect(player.isPlaying).toBe(false);
  });

  it('never resumes a voice the listener paused', async () => {
    await start();
    h.sources[0].isStalled = true;
    breakSound();
    togglePlay();
    await vi.advanceTimersByTimeAsync(120_000);
    h.sources[0].onReady();
    await settle();
    expect(player.voice.id).toBe('a');
    expect(player.isPlaying).toBe(false);
    expect(h.element.paused).toBe(true);
  });
});

describe('player details', () => {
  it('remembers the volume', () => {
    setVolume(0.4);
    expect(h.element.volume).toBe(0.4);
    expect(localStorage.getItem('warpnet.voices.volume')).toBe('0.4');
  });

  it('formats time', () => {
    expect([0, 61.9, 3725, NaN].map(formatDuration)).toEqual(['0:00', '1:01', '1:02:05', '0:00']);
  });
});
