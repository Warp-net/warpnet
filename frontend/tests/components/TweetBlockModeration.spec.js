import { describe, it, expect, beforeAll, afterAll, beforeEach, vi } from 'vitest';
import { render, fireEvent, waitFor } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    isTrusted: vi.fn(() => Promise.resolve(true)),
    isStrangerMediaShown: vi.fn(() => false),
    getProfile: vi.fn(),
    getImage: vi.fn(),
    getTweet: vi.fn(),
    getOwnerProfile: vi.fn(),
    getTweetStats: vi.fn(),
    hasReactor: vi.fn(),
    getReactorEmoji: vi.fn(),
    hasRetweeter: vi.fn(),
    hasBookmark: vi.fn(),
    viewTweet: vi.fn(),
  },
}));

import TweetBlock from '@/components/TweetBlock.vue';
import { warpnetService } from '@/service/service';

class SilentIntersectionObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const renderTweet = (tweet) =>
  render(TweetBlock, {
    props: { tweet },
    global: {
      mocks: {
        $filters: { timeago: () => 'just now' },
        $router: { push: vi.fn() },
      },
    },
  });

const hiddenTweet = {
  id: 't1',
  user_id: 'author1',
  username: 'author',
  text: 'banned words https://example.com',
  created_at: '2026-05-04T00:00:00Z',
  parent_id: '',
  root_id: '',
  retweeted_by: '',
  moderation: { is_ok: false, reason: 'Hate' },
};

let logSpy, errSpy;
beforeAll(() => {
  logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
  errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
  vi.stubGlobal('IntersectionObserver', SilentIntersectionObserver);
});
afterAll(() => {
  logSpy.mockRestore();
  errSpy.mockRestore();
  vi.unstubAllGlobals();
});

beforeEach(() => {
  vi.clearAllMocks();
  warpnetService.getProfile.mockResolvedValue({ id: 'author1', username: 'author', avatar_key: '' });
  warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'viewer1', node_id: 'node-viewer' });
  warpnetService.getTweetStats.mockResolvedValue({ tweet_id: 't1' });
  warpnetService.getReactorEmoji.mockResolvedValue('');
  warpnetService.hasRetweeter.mockResolvedValue(false);
  warpnetService.hasBookmark.mockResolvedValue(false);
});

describe('TweetBlock hidden by moderation', () => {
  it('opens and hides the text, links left inert', async () => {
    const { getByText, findByRole, getByRole, queryByText, container } = renderTweet({ ...hiddenTweet });
    const show = await findByRole('button', { name: 'Show' });
    expect(queryByText(/banned words/)).toBeNull();

    await fireEvent.click(show);
    expect(getByText(/banned words/)).toBeInTheDocument();
    expect(container.querySelector('a[href^="https://example.com"]')).toBeNull();

    await fireEvent.click(getByRole('button', { name: 'Hide' }));
    expect(queryByText(/banned words/)).toBeNull();
  });

  it.each([
    ['child exploitation', { moderation: { is_ok: false, reason: 'Hate, Child Exploitation' } }],
    ['a verdict without a reason', { moderation: { is_ok: false } }],
    ['a tweet without text', { text: '' }],
  ])('has no button for %s', async (_, override) => {
    const { findByText, queryByRole } = renderTweet({ ...hiddenTweet, ...override });
    await findByText(/Moderated:/);
    expect(queryByRole('button', { name: 'Show' })).toBeNull();
  });
});
