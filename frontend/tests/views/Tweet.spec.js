import { describe, it, expect, beforeAll, afterAll, beforeEach, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/vue';
import { nextTick } from 'vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getOwnerProfile: vi.fn(),
    getTweet: vi.fn(),
    getReply: vi.fn(),
    getReplies: vi.fn(),
    replyTweet: vi.fn(),
    isDataSaverEnabled: vi.fn(),
    isUnfamiliar: vi.fn(),
  },
}));

import Tweet from '@/views/Tweet.vue';
import { warpnetService } from '@/service/service';

const renderTweet = ({ params = { id: 't1' }, query = {} } = {}) =>
  render(Tweet, {
    global: {
      mocks: {
        $router: { back: vi.fn(), push: vi.fn() },
        $route: { params, query },
      },
      stubs: {
        SideNav: true,
        DefaultRightBar: true,
        EmojiPicker: true,
        Loader: {
          props: ['loading'],
          template: '<div v-if="loading" data-testid="loader" />',
        },
        TweetBlock: {
          props: ['tweet', 'ownRootId'],
          template: '<div :data-own-root="ownRootId">{{ tweet.text }}</div>',
        },
      },
    },
  });

let logSpy, errSpy;
beforeAll(() => {
  logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
  errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
});
afterAll(() => {
  logSpy.mockRestore();
  errSpy.mockRestore();
});

beforeEach(() => {
  vi.clearAllMocks();
  warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'me' });
  warpnetService.getTweet.mockResolvedValue({
    id: 't1',
    user_id: 'author1',
    text: 'root tweet',
  });
  warpnetService.getReplies.mockResolvedValue([]);
  warpnetService.isDataSaverEnabled.mockReturnValue(true);
  warpnetService.isUnfamiliar.mockImplementation((id) => Promise.resolve(id === 'stranger'));
});

describe('Tweet.vue', () => {
  it('shows the thread above a reply opened from a notification', async () => {
    warpnetService.getReply.mockImplementation(({ replyId }) => Promise.resolve(
      replyId === 'theirs'
        ? { id: 'theirs', user_id: 'fedi', parent_id: 'mine', parent_user_id: 'me', root_id: 'post', text: 'their answer' }
        : { id: 'mine', user_id: 'me', parent_id: 'post', parent_user_id: 'fedi', root_id: 'post', text: 'my reply' }
    ));
    warpnetService.getTweet.mockImplementation(({ userId, tweetId }) => Promise.resolve(
      userId === 'fedi' && tweetId === 'post' ? { id: 'post', user_id: 'fedi', text: 'fediverse post' } : {}
    ));
    renderTweet({ params: { id: 'theirs' }, query: { u: 'me', parent: 'mine', root: 'post' } });

    expect(await screen.findByText('fediverse post')).toBeInTheDocument();
    const texts = [...document.querySelectorAll('[data-own-root]')].map((el) => el.textContent);
    expect(texts.slice(0, 3)).toEqual(['fediverse post', 'my reply', 'their answer']);
    expect(warpnetService.getReply).toHaveBeenCalledWith({ parentId: 'post', rootId: 'post', replyId: 'mine', userId: 'me' });
  });

  it('folds replies from unfamiliar people under the owner\'s own tweet', async () => {
    warpnetService.getTweet.mockResolvedValue({ id: 't1', user_id: 'me', text: 'my tweet' });
    warpnetService.getReplies.mockResolvedValue([
      { id: 'r1', user_id: 'friend', text: 'friendly reply' },
      { id: 'r2', user_id: 'stranger', text: 'spam reply' },
    ]);
    renderTweet();

    expect(await screen.findByText('friendly reply')).toBeInTheDocument();
    const more = await screen.findByRole('button', { name: 'Show 1 reply from unfamiliar people' });
    expect(screen.queryByText('spam reply')).not.toBeInTheDocument();

    more.click();
    expect(await screen.findByText('spam reply')).toBeInTheDocument();
  });

  it('keeps every reply in place under someone else\'s tweet', async () => {
    warpnetService.getReplies.mockResolvedValue([
      { id: 'r2', user_id: 'stranger', text: 'spam reply' },
    ]);
    renderTweet();

    expect(await screen.findByText('spam reply')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /unfamiliar people/ })).not.toBeInTheDocument();
  });

  it('renders the fetched tweet', async () => {
    renderTweet();

    expect(await screen.findByText('root tweet')).toBeInTheDocument();
  });

  it('shows the not-found state when the tweet cannot be fetched', async () => {
    warpnetService.getTweet.mockResolvedValue(null);

    renderTweet();

    expect(await screen.findByText(/Tweet not found/i)).toBeInTheDocument();
  });

  it('a hanging replies request does not block the tweet render', async () => {
    warpnetService.getReplies.mockImplementation(() => new Promise(() => {}));

    renderTweet();

    expect(
      await screen.findByText('root tweet', undefined, { timeout: 3000 })
    ).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByTestId('loader')).not.toBeInTheDocument());
  });

  it('fills the replies in when they arrive late', async () => {
    let resolveReplies;
    warpnetService.getReplies.mockImplementation(
      () => new Promise((resolve) => { resolveReplies = resolve; }),
    );

    renderTweet();
    await screen.findByText('root tweet');
    expect(screen.queryByText('late reply')).not.toBeInTheDocument();

    resolveReplies([{ id: 'r1', user_id: 'bob', text: 'late reply' }]);

    expect(await screen.findByText('late reply')).toBeInTheDocument();
  });
});

describe('Tweet.vue voices in a reply', () => {
  const chosen = [{ id: 'v', title: 'song', audio_key: 'k', duration_ms: 1000, user_id: 'me' }];

  it('sends a reply with a voice and no text', async () => {
    warpnetService.replyTweet.mockResolvedValue({ id: 'r1', user_id: 'me', text: 'song', voices: chosen });
    renderTweet();
    const attach = await screen.findByLabelText('Attach voice messages');
    expect(attach.disabled).toBe(false);
    expect(screen.getByText('Reply').disabled).toBe(true);
    warpnetService.getVoices = vi.fn().mockResolvedValue({ voices: chosen, total: 1, hasMore: false });
    await fireEvent.click(attach);
    await fireEvent.click(await screen.findByRole('checkbox'));
    await fireEvent.click(screen.getByText('Attach'));
    await waitFor(() => expect(screen.getByText('Reply').disabled).toBe(false));
    await fireEvent.click(screen.getByText('Reply'));
    expect(warpnetService.replyTweet).toHaveBeenCalledWith(expect.objectContaining({ text: '', voices: chosen }));
    await waitFor(() => expect(screen.getByText('Reply').disabled).toBe(true));
  });

  it('does not offer voices under a sponsored tweet', async () => {
    warpnetService.getTweet.mockResolvedValue({ id: 't1', user_id: 'author1', text: '', price: { units: 1 } });
    renderTweet();
    expect((await screen.findByLabelText('Attach voice messages')).disabled).toBe(true);
  });
});

describe('Tweet.vue thread owner', () => {
  const replyPage = { params: { id: 'r1' }, query: { u: 'bob', parent: 't1', root: 't1' } };

  beforeEach(() => {
    warpnetService.getReply.mockResolvedValue({
      id: 'r1', user_id: 'bob', text: 'a reply', parent_id: 't1', root_id: 't1',
    });
  });

  it('marks the replies under the owner\'s own tweet as their thread', async () => {
    warpnetService.getTweet.mockResolvedValue({ id: 't1', user_id: 'me', text: 'my tweet' });
    warpnetService.getReplies.mockResolvedValue([{ id: 'r1', user_id: 'bob', text: 'a reply' }]);

    renderTweet();

    const reply = await screen.findByText('a reply');
    await waitFor(() => expect(reply).toHaveAttribute('data-own-root', 't1'));
    expect(warpnetService.getTweet).toHaveBeenCalledTimes(1);
  });

  it('does not mark the replies under someone else\'s tweet', async () => {
    warpnetService.getReplies.mockResolvedValue([{ id: 'r1', user_id: 'bob', text: 'a reply' }]);

    renderTweet();

    expect(await screen.findByText('a reply')).toHaveAttribute('data-own-root', '');
    expect(warpnetService.getTweet).toHaveBeenCalledTimes(1);
  });

  it('finds the root among the owner\'s tweets on a reply page', async () => {
    warpnetService.getTweet.mockResolvedValue({ id: 't1', user_id: 'me', text: 'my tweet' });
    warpnetService.getReplies.mockResolvedValue([{ id: 'r2', user_id: 'carol', text: 'nested reply' }]);

    renderTweet(replyPage);

    const nested = await screen.findByText('nested reply');
    await waitFor(() => expect(nested).toHaveAttribute('data-own-root', 't1'));
    expect(screen.getByText('a reply')).toHaveAttribute('data-own-root', 't1');
    expect(warpnetService.getTweet).toHaveBeenCalledWith({ userId: 'me', tweetId: 't1' });
  });

  it('does not mark a reply page whose root is not the owner\'s', async () => {
    warpnetService.getTweet.mockResolvedValue({ code: 404, message: 'tweet not found' });
    warpnetService.getReplies.mockResolvedValue([{ id: 'r2', user_id: 'carol', text: 'nested reply' }]);

    renderTweet(replyPage);

    const nested = await screen.findByText('nested reply');
    await waitFor(() => expect(warpnetService.getTweet).toHaveBeenCalled());
    await warpnetService.getTweet.mock.results[0].value;
    await nextTick();
    expect(nested).toHaveAttribute('data-own-root', '');
  });
});
