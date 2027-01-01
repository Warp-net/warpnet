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
  text: 'banned words https://example.com https://youtu.be/dQw4w9WgXcQ',
  created_at: '2026-05-04T00:00:00Z',
  parent_id: '',
  root_id: '',
  retweeted_by: '',
  image_keys: ['img-1'],
  quoted_tweet_id: 'q1',
  quoted_user_id: 'author2',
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
  it('shows only the verdict and loads none of the content', async () => {
    const { getByText, queryByText, container } = renderTweet({ ...hiddenTweet });
    await waitFor(() => expect(getByText(/Hate/)).toBeInTheDocument());

    expect(queryByText(/banned words/)).toBeNull();
    expect(container.querySelector('iframe')).toBeNull();
    expect(container.querySelector('.fa-retweet')).toBeNull();
    expect(warpnetService.getImage).not.toHaveBeenCalled();
    expect(warpnetService.getTweet).not.toHaveBeenCalled();
    expect(warpnetService.viewTweet).not.toHaveBeenCalled();
  });

  it('opens the text on this device only, links left inert', async () => {
    const { getByText, getByRole, queryByText, container } = renderTweet({ ...hiddenTweet });
    const calls = () => Object.values(warpnetService).reduce((n, fn) => n + fn.mock.calls.length, 0);
    await waitFor(() => expect(getByText(/Hate/)).toBeInTheDocument());
    await new Promise((r) => setTimeout(r, 0));
    const before = calls();

    await fireEvent.click(getByRole('button', { name: 'Show' }));

    expect(getByText(/banned words/)).toBeInTheDocument();
    expect(container.querySelector('a[href^="https://example.com"]')).toBeNull();
    expect(container.querySelector('iframe')).toBeNull();
    expect(calls()).toBe(before);

    await fireEvent.click(getByRole('button', { name: 'Hide' }));
    expect(queryByText(/banned words/)).toBeNull();
  });

  it('offers nothing to open when the node sent no text', async () => {
    const { getByText, queryByRole } = renderTweet({ ...hiddenTweet, text: '' });
    await waitFor(() => expect(getByText(/Hate/)).toBeInTheDocument());
    expect(queryByRole('button', { name: 'Show' })).toBeNull();
  });

  it('does not quote a hidden tweet', async () => {
    warpnetService.getTweet.mockResolvedValue({ ...hiddenTweet, id: 'q1' });
    const { findByText, queryByText } = renderTweet({ ...hiddenTweet, text: 'my quote', moderation: null });
    await findByText('Quoted tweet unavailable');
    expect(queryByText(/banned words/)).toBeNull();
  });
});
