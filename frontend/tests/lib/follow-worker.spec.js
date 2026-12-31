import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';

vi.mock('@/service/service', () => ({ warpnetService: { listFollowingIds: vi.fn(), followUser: vi.fn() } }));

import { startFollowWorker } from '@/lib/follow-worker';
import { warpnetService } from '@/service/service';

const minute = 60 * 1000;
const week = 7 * 24 * 60 * minute;

beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  localStorage.clear();
  vi.spyOn(console, 'warn').mockImplementation(() => {});
  warpnetService.listFollowingIds.mockResolvedValue(['bob', '@ann@mastodon.social', 'carol']);
});
afterEach(() => {
  startFollowWorker(null);
  vi.useRealTimers();
});

describe('follow worker', () => {
  it('follows everyone again once a week, one by one, without bridged users', async () => {
    startFollowWorker('me');
    await vi.advanceTimersByTimeAsync(9 * minute);
    expect(warpnetService.followUser).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(minute + 1500);
    expect(warpnetService.followUser.mock.calls).toEqual([['bob']]);
    await vi.advanceTimersByTimeAsync(minute);
    expect(warpnetService.followUser.mock.calls).toEqual([['bob'], ['carol']]);

    await vi.advanceTimersByTimeAsync(week - 2 * 60 * minute);
    expect(warpnetService.followUser).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(3 * 60 * minute);
    expect(warpnetService.followUser).toHaveBeenCalledTimes(4);
  });

  it('does not start over after a reload', async () => {
    localStorage.setItem('warpnet.follows.resent.me', String(Date.now()));
    startFollowWorker('me');
    await vi.advanceTimersByTimeAsync(24 * 60 * minute);
    expect(warpnetService.listFollowingIds).not.toHaveBeenCalled();
  });

  it('stops at the logout and tries again later when the node fails', async () => {
    warpnetService.listFollowingIds.mockRejectedValueOnce(new Error('node unreachable'));
    startFollowWorker('me');
    await vi.advanceTimersByTimeAsync(11 * minute);
    expect(warpnetService.followUser).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(60 * minute + 1500);
    startFollowWorker(null);
    const calls = warpnetService.followUser.mock.calls.length;
    await vi.advanceTimersByTimeAsync(week * 2);
    expect(warpnetService.followUser).toHaveBeenCalledTimes(calls);
  });
});
