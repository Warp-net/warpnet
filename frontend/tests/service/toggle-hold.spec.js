/* SPDX-License-Identifier: AGPL-3.0-or-later */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';

vi.mock('@/lib/transport', () => ({
  Call: vi.fn(),
  ConsumePendingDeepLink: vi.fn(),
  IsFirstRun: vi.fn(() => false),
  IsDesktop: vi.fn(() => false),
}));

import {
  warpnetService, PUBLIC_POST_FOLLOW, PUBLIC_POST_UNFOLLOW, PUBLIC_POST_REACT, PUBLIC_POST_UNREACT,
} from '@/service/service';
import { Call } from '@/lib/transport';

const owner = { user_id: 'owner1', username: 'Owner', node_id: 'node-owner' };
const sentPaths = () => Call.mock.calls.map(([req]) => req.path);

beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  vi.spyOn(warpnetService, 'getOwnerProfile').mockReturnValue(owner);
  Call.mockResolvedValue({ body: {} });
});

afterEach(async () => {
  await vi.runAllTimersAsync();
  vi.useRealTimers();
});

// The node tells the other node about a toggle in the background, after it
// answers; the opposite toggle must not overtake that notice.
describe('toggles of one target', () => {
  it('send the opposite toggle a second after the previous answer', async () => {
    await warpnetService.followUser('u1');
    const unfollowed = warpnetService.unfollowUser('u1');

    await vi.advanceTimersByTimeAsync(999);
    expect(sentPaths()).toEqual([PUBLIC_POST_FOLLOW]);

    await vi.advanceTimersByTimeAsync(1);
    await unfollowed;
    expect(sentPaths()).toEqual([PUBLIC_POST_FOLLOW, PUBLIC_POST_UNFOLLOW]);
  });

  it('keep their order when clicked faster than the node answers', async () => {
    let answer;
    Call.mockImplementationOnce(() => new Promise((resolve) => { answer = resolve; }));
    const reacted = warpnetService.reactToTweet('t1', 'author', '🔥');
    const unreacted = warpnetService.unreactTweet('RT:t1', 'author');

    await vi.advanceTimersByTimeAsync(5000);
    expect(sentPaths()).toEqual([PUBLIC_POST_REACT]);

    answer({ body: {} });
    await reacted;
    await vi.advanceTimersByTimeAsync(1000);
    await unreacted;
    expect(sentPaths()).toEqual([PUBLIC_POST_REACT, PUBLIC_POST_UNREACT]);
  });

  it('do not hold another target', async () => {
    await warpnetService.followUser('u1');
    await warpnetService.followUser('u2');
    expect(sentPaths()).toEqual([PUBLIC_POST_FOLLOW, PUBLIC_POST_FOLLOW]);
  });

  it('do not stall after a failed toggle', async () => {
    Call.mockRejectedValueOnce(new Error('node down'));
    await expect(warpnetService.followUser('u3')).rejects.toThrow();
    const retried = warpnetService.followUser('u3');

    await vi.advanceTimersByTimeAsync(1000);
    await retried;
    expect(sentPaths()).toEqual([PUBLIC_POST_FOLLOW, PUBLIC_POST_FOLLOW]);
  });
});
