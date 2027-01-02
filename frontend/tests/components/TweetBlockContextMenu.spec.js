import { describe, it, expect, beforeAll, afterAll, beforeEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    isTrusted: vi.fn(() => Promise.resolve(true)),
    isStrangerMediaShown: vi.fn(() => false),
    getProfile: vi.fn(),
    getImage: vi.fn(),
    getOwnerProfile: vi.fn(),
    getTweetStats: vi.fn(),
    hasReactor: vi.fn(),
    getReactorEmoji: vi.fn(),
    hasRetweeter: vi.fn(),
    viewTweet: vi.fn(),
    isBookmarked: vi.fn(),
    deleteReply: vi.fn(),
  },
}));

import TweetBlock from '@/components/TweetBlock.vue';
import { warpnetService } from '@/service/service';

class FakeIntersectionObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const reply = (over = {}) => ({
  id: 'r1',
  user_id: 'stranger',
  username: 'stranger',
  text: 'unwanted reply',
  created_at: '2026-10-16T10:00:00Z',
  parent_id: 't1',
  parent_user_id: 'owner1',
  root_id: 't1',
  ...over,
});

const renderReply = (tweet, ownRootId) =>
  render(TweetBlock, {
    props: { tweet, ownRootId },
    global: {
      mocks: {
        $filters: { timeago: () => 'just now' },
        $router: { push: vi.fn() },
      },
      directives: { linkify: {} },
    },
  });

let logSpy, errSpy, warnSpy;
beforeAll(() => {
  logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
  errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
  warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {});
  vi.stubGlobal('IntersectionObserver', FakeIntersectionObserver);
});
afterAll(() => {
  logSpy.mockRestore();
  errSpy.mockRestore();
  warnSpy.mockRestore();
  vi.unstubAllGlobals();
});

beforeEach(() => {
  vi.clearAllMocks();
  warpnetService.getProfile.mockResolvedValue({ id: 'stranger', username: 'stranger', avatar_key: '' });
  warpnetService.getImage.mockResolvedValue(null);
  warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'owner1', node_id: 'node-owner' });
  warpnetService.getTweetStats.mockResolvedValue({ tweet_id: 'r1' });
  warpnetService.hasReactor.mockResolvedValue(false);
  warpnetService.getReactorEmoji.mockResolvedValue('');
  warpnetService.hasRetweeter.mockResolvedValue(false);
  warpnetService.isBookmarked.mockResolvedValue(false);
  warpnetService.deleteReply.mockResolvedValue({});
});

const offered = async (target) => {
  let items;
  const onMenu = (e) => { items = e.menuItems; };
  document.addEventListener('contextmenu', onMenu);
  await fireEvent.contextMenu(target);
  document.removeEventListener('contextmenu', onMenu);
  return items;
};
const labels = (items) => items.map((item) => item.label);

describe('TweetBlock context menu', () => {
  it('offers no deletion on a stranger\'s tweet', async () => {
    renderReply(reply());

    expect(labels(await offered(await screen.findByText('unwanted reply'))))
      .toEqual(['Reply', 'Retweet', 'Copy text']);
  });

  it('asks before deleting the owner\'s tweet', async () => {
    renderReply(reply({ user_id: 'owner1' }));

    const items = await offered(await screen.findByText('unwanted reply'));
    expect(labels(items)).toEqual(['Reply', 'Retweet', 'Copy text', 'Delete tweet']);
    items.at(-1).run();
    expect(await screen.findByText('Delete tweet?')).toBeInTheDocument();
  });

  it('does not offer the text a moderator hid', async () => {
    renderReply(reply({ moderation: { is_ok: false, reason: 'spam' } }));

    expect(labels(await offered(await screen.findByText(/Moderated/)))).toEqual(['Reply', 'Retweet']);
  });

  it('offers nothing inside its own dialog', async () => {
    renderReply(reply({ user_id: 'owner1' }));
    (await offered(await screen.findByText('unwanted reply'))).at(-1).run();

    expect(await offered(await screen.findByText('Delete tweet?'))).toBeUndefined();
  });
});
