import { describe, it, expect, beforeAll, afterAll, beforeEach, vi } from 'vitest';
import { render, waitFor } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    isTrusted: vi.fn(() => Promise.resolve(true)),
    isStrangerMediaShown: vi.fn(() => false),
    getProfile: vi.fn(),
    getImage: vi.fn(),
    getOwnerProfile: vi.fn(),
    getTweetStats: vi.fn(),
    getReactorEmoji: vi.fn(),
    hasRetweeter: vi.fn(),
    hasBookmark: vi.fn(),
    viewTweet: vi.fn(),
  },
}));

vi.mock('@/lib/toast', () => ({ toast: { error: vi.fn(), success: vi.fn() } }));

import TweetBlock from '@/components/TweetBlock.vue';
import { warpnetService } from '@/service/service';

class FakeIntersectionObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}

let logSpy, errSpy;
beforeAll(() => {
  logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
  errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
  vi.stubGlobal('IntersectionObserver', FakeIntersectionObserver);
});
afterAll(() => {
  logSpy.mockRestore();
  errSpy.mockRestore();
  vi.unstubAllGlobals();
});

beforeEach(() => {
  vi.clearAllMocks();
  warpnetService.getProfile.mockResolvedValue({ id: 'author1', username: 'author', avatar_key: '' });
  warpnetService.getImage.mockResolvedValue(null);
  warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'viewer1', node_id: 'node-viewer' });
  warpnetService.getReactorEmoji.mockResolvedValue('');
  warpnetService.hasRetweeter.mockResolvedValue(false);
  warpnetService.hasBookmark.mockResolvedValue(false);
  warpnetService.viewTweet.mockResolvedValue(0);
  warpnetService.getTweetStats.mockResolvedValue({
    tweet_id: 't1',
    retweets_count: 0,
    reactions_count: 0,
    replies_count: 0,
    views_count: 0,
  });
});

const baseTweet = {
  id: 't1',
  user_id: 'author1',
  username: 'author',
  text: 'hello world',
  created_at: '2026-05-04T00:00:00Z',
  parent_id: '',
  root_id: '',
  retweeted_by: '',
  image_keys: [],
};

const renderTweet = async (overrides = {}) => {
  const view = render(TweetBlock, {
    props: { tweet: { ...baseTweet, ...overrides } },
    global: {
      mocks: {
        $filters: { timeago: () => 'just now' },
        $router: { push: vi.fn() },
      },
    },
  });
  await waitFor(() => expect(warpnetService.hasBookmark).toHaveBeenCalled());
  return view;
};

const header = () => document.querySelector('[data-testid="recommendation-header"]');

describe('TweetBlock recommendation header', () => {
  it('says a followee liked it, without naming who', async () => {
    await renderTweet({ recommendation: { reason: 'like', at: '2026-05-04T01:00:00Z' } });

    expect(header().textContent).toContain('Liked by someone you follow');
    expect(header().querySelector('i').className).toContain('fa-heart');
  });

  it('says a followee replied to it', async () => {
    await renderTweet({ recommendation: { reason: 'reply', at: '2026-05-04T01:00:00Z' } });

    expect(header().textContent).toContain('Someone you follow replied');
    expect(header().querySelector('i').className).toContain('fa-comment');
  });

  it('is absent from a tweet nobody recommended', async () => {
    await renderTweet();

    expect(header()).toBeNull();
  });

  it('ignores a reason it does not know', async () => {
    await renderTweet({ recommendation: { reason: 'retweet' } });

    expect(header()).toBeNull();
  });
});
