import { describe, it, expect, beforeAll, afterAll, beforeEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getOwnerProfile: vi.fn(),
    getProfile: vi.fn(),
    getGatewaySettings: vi.fn(),
    getImage: vi.fn(),
    getUsers: vi.fn(),
    getTweets: vi.fn(),
    getReplies: vi.fn(),
    getUserRepliesPage: vi.fn(),
    getReactions: vi.fn(),
    getFollowers: vi.fn(),
    getFollowings: vi.fn(),
    isFollowing: vi.fn(),
    isFollower: vi.fn(),
    isUserBlocked: vi.fn(),
    isUserMuted: vi.fn(),
    isTrusted: vi.fn(),
    checkLinkedAccount: vi.fn(),
    createChat: vi.fn(),
    acceptChat: vi.fn(),
  },
}));

import Profile from '@/views/Profile.vue';
import linkify from '@/directives/linkify.directive';
import { warpnetService } from '@/service/service';

const scrollDirective = { mounted() {}, updated() {}, unmounted() {} };
const linkifyDirective = { mounted() {}, updated() {}, unmounted() {} };

const tweetsStub = {
  props: ['tweets'],
  template: '<div><article v-for="t in tweets" :key="t.id">{{ t.text }}</article></div>',
};

const renderProfile = (id = 'alice', directive = linkifyDirective, push = vi.fn()) =>
  render(Profile, {
    global: {
      mocks: {
        $router: { push },
        $route: { params: { id } },
      },
      directives: { scroll: scrollDirective, linkify: directive },
      stubs: {
        SideNav: true,
        DefaultRightBar: true,
        Loader: true,
        ConfirmDialog: true,
        ReportDialog: true,
        EditProfileOverlay: true,
        SetUpProfileOverlay: true,
        Tweets: tweetsStub,
      },
    },
  });

const textTweet = { id: 't1', user_id: 'alice', text: 'plain tweet', created_at: '2026-01-01T10:00:00Z' };
const photoTweet = {
  id: 't2',
  user_id: 'alice',
  text: 'tweet with a photo',
  image_keys: ['img-1'],
  created_at: '2026-01-02T10:00:00Z',
};

let logSpy, errSpy, warnSpy;
beforeAll(() => {
  logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
  errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
  warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {});
});
afterAll(() => {
  logSpy.mockRestore();
  errSpy.mockRestore();
  warnSpy.mockRestore();
});

beforeEach(() => {
  vi.clearAllMocks();
  warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'alice', username: 'Alice' });
  warpnetService.getProfile.mockResolvedValue({
    id: 'alice',
    user_id: 'alice',
    username: 'Alice',
    created_at: '2025-12-01T10:00:00Z',
  });
  warpnetService.getImage.mockResolvedValue('');
  warpnetService.getUserRepliesPage.mockResolvedValue({ tweets: [], cursor: 'end' });
  warpnetService.getGatewaySettings.mockResolvedValue({ node_id: 'GW' });
  warpnetService.getUsers.mockResolvedValue([]);
  warpnetService.getFollowers.mockResolvedValue([]);
  warpnetService.getFollowings.mockResolvedValue([]);
  warpnetService.isFollowing.mockResolvedValue(false);
  warpnetService.isFollower.mockResolvedValue(false);
  warpnetService.isUserBlocked.mockResolvedValue(false);
  warpnetService.isUserMuted.mockResolvedValue(false);
  warpnetService.isTrusted.mockResolvedValue(false);
  warpnetService.getReplies.mockResolvedValue([]);
  warpnetService.getReactions.mockResolvedValue({ items: [] });
  warpnetService.getTweets.mockImplementation(({ cursorReset }) =>
    Promise.resolve(cursorReset ? [photoTweet, textTweet] : [])
  );
});

describe('Profile.vue first paint under hanging elements', () => {
  it('renders the tweets even when avatar and background blobs hang', async () => {
    warpnetService.getImage.mockImplementation(() => new Promise(() => {}));

    renderProfile();

    expect(
      await screen.findByText('plain tweet', undefined, { timeout: 3000 })
    ).toBeInTheDocument();
  });

  it('renders the tweets while the followers list hangs', async () => {
    warpnetService.getFollowers.mockImplementation(() => new Promise(() => {}));
    warpnetService.getFollowings.mockImplementation(() => new Promise(() => {}));

    renderProfile();

    expect(
      await screen.findByText('plain tweet', undefined, { timeout: 3000 })
    ).toBeInTheDocument();
  });

  it('shows the profile header even when the tweets request hangs', async () => {
    warpnetService.getTweets.mockImplementation(() => new Promise(() => {}));

    renderProfile();

    expect(
      await screen.findByRole('heading', { name: 'Alice' })
    ).toBeInTheDocument();
  });
});

describe('Profile.vue resolution hint', () => {
  it('resolves a bridged profile through the gateway', async () => {
    warpnetService.getGatewaySettings.mockResolvedValue({ node_id: 'GW' });
    warpnetService.getProfile.mockResolvedValue({
      id: 'bob@mastodon.social',
      username: 'Bob',
      network: 'mastodon',
      created_at: '2025-12-01T10:00:00Z',
    });

    renderProfile('bob@mastodon.social');

    expect(await screen.findByRole('heading', { name: 'Bob' })).toBeInTheDocument();
    expect(warpnetService.getProfile).toHaveBeenCalledWith('bob@mastodon.social', 'GW');
  });

  it('asks nothing of the gateway for a native profile', async () => {
    renderProfile();

    expect(await screen.findByRole('heading', { name: 'Alice' })).toBeInTheDocument();
    expect(warpnetService.getGatewaySettings).not.toHaveBeenCalled();
    expect(warpnetService.getProfile).toHaveBeenCalledWith('alice', undefined);
  });
});

describe('Profile.vue bio', () => {
  const bridged = (bio) => ({
    id: 'eff@mastodon.social',
    username: 'EFF',
    network: 'mastodon',
    bio,
    created_at: '2025-12-01T10:00:00Z',
  });

  it('decodes the entities a bridged bio arrives with', async () => {
    warpnetService.getProfile.mockResolvedValue(bridged('We&#39;re the Electronic Frontier Foundation'));

    renderProfile('eff@mastodon.social');

    expect(
      await screen.findByText("We're the Electronic Frontier Foundation")
    ).toBeInTheDocument();
  });

  it('keeps a decoded tag as text through v-linkify', async () => {
    warpnetService.getProfile.mockResolvedValue(bridged('&lt;img src=x onerror=alert(1)&gt; hi'));

    const { container } = renderProfile('eff@mastodon.social', linkify);

    expect(await screen.findByText('<img src=x onerror=alert(1)> hi')).toBeInTheDocument();
    expect(container.querySelector('img[src="x"]')).toBeNull();
  });

  it('leaves a native bio exactly as typed', async () => {
    warpnetService.getProfile.mockResolvedValue({
      id: 'alice',
      username: 'Alice',
      bio: 'Tom &amp; Jerry',
      created_at: '2025-12-01T10:00:00Z',
    });

    renderProfile();

    expect(await screen.findByText('Tom &amp; Jerry')).toBeInTheDocument();
  });
});

describe('Profile.vue tabs', () => {
  it('shows the reactions empty state instead of crashing on the Reactions tab', async () => {
    renderProfile();
    await waitFor(() => expect(screen.getByText('plain tweet')).toBeInTheDocument());

    await fireEvent.click(screen.getByRole('button', { name: 'Reactions' }));

    expect(
      await screen.findByText(/Nothing reacted yet/i)
    ).toBeInTheDocument();
  });

  it('keeps only tweets carrying a photo or a video in the media tab', async () => {
    renderProfile();
    await waitFor(() => expect(screen.getByText('plain tweet')).toBeInTheDocument());

    await fireEvent.click(screen.getByRole('button', { name: 'Media' }));

    await waitFor(() => expect(screen.queryByText('plain tweet')).not.toBeInTheDocument());
    expect(screen.getByText('tweet with a photo')).toBeInTheDocument();
  });

  it('pages further into the profile when the first page holds no media', async () => {
    const videoTweet = {
      id: 't3',
      user_id: 'alice',
      text: 'tweet with a video',
      video_key: 'vid-1',
      created_at: '2026-01-03T10:00:00Z',
    };
    warpnetService.getTweets.mockImplementation(({ cursorReset }) =>
      Promise.resolve(cursorReset ? [textTweet] : [videoTweet])
    );

    renderProfile();
    await waitFor(() => expect(screen.getByText('plain tweet')).toBeInTheDocument());

    await fireEvent.click(screen.getByRole('button', { name: 'Media' }));

    await waitFor(() => expect(screen.getByText('tweet with a video')).toBeInTheDocument());
  });

  it('shows the owner replies from their own threads next to their tweets', async () => {
    warpnetService.getReplies.mockImplementation(({ parentId }) =>
      Promise.resolve(
        parentId === 't1'
          ? [
              { id: 'r1', user_id: 'alice', parent_id: 't1', text: 'my own follow-up', created_at: '2026-01-01T11:00:00Z' },
              { id: 'r2', user_id: 'bob', parent_id: 't1', text: 'someone else answer', created_at: '2026-01-01T12:00:00Z' },
            ]
          : []
      )
    );

    renderProfile();
    await waitFor(() => expect(screen.getByText('plain tweet')).toBeInTheDocument());

    await fireEvent.click(screen.getByRole('button', { name: 'Tweets and replies' }));

    await waitFor(() => expect(screen.getByText('my own follow-up')).toBeInTheDocument());
    expect(screen.getByText('plain tweet')).toBeInTheDocument();
    expect(screen.queryByText('someone else answer')).not.toBeInTheDocument();
  });

  it('shows the owner replies under other people tweets', async () => {
    warpnetService.getReplies.mockResolvedValue([]);
    warpnetService.getUserRepliesPage.mockResolvedValue({
      tweets: [{ id: 'r3', user_id: 'alice', parent_id: 'fedi-1', root_id: 'fedi-1', text: 'reply to a fediverse post', created_at: '2026-01-01T13:00:00Z' }],
      cursor: 'end',
    });

    renderProfile();
    await waitFor(() => expect(screen.getByText('plain tweet')).toBeInTheDocument());

    await fireEvent.click(screen.getByRole('button', { name: 'Tweets and replies' }));

    await waitFor(() => expect(screen.getByText('reply to a fediverse post')).toBeInTheDocument());
    expect(warpnetService.getUserRepliesPage).toHaveBeenCalledWith({ userId: 'alice', cursor: '' });
  });

  it('leaves the tweets tab free of replies', async () => {
    warpnetService.getReplies.mockResolvedValue([
      { id: 'r1', user_id: 'alice', parent_id: 't1', text: 'my own follow-up', created_at: '2026-01-01T11:00:00Z' },
    ]);

    renderProfile();
    await waitFor(() => expect(screen.getByText('plain tweet')).toBeInTheDocument());

    await fireEvent.click(screen.getByRole('button', { name: 'Tweets and replies' }));
    await waitFor(() => expect(screen.getByText('my own follow-up')).toBeInTheDocument());

    await fireEvent.click(screen.getByRole('button', { name: 'Tweets' }));

    await waitFor(() => expect(screen.queryByText('my own follow-up')).not.toBeInTheDocument());
    expect(screen.getByText('plain tweet')).toBeInTheDocument();
  });
});

describe('Profile.vue loading states', () => {
  const bob = { id: 'bob', user_id: 'bob', username: 'Bob', created_at: '2025-12-01T10:00:00Z' };

  it('spins instead of claiming an empty feed while the tweets load', async () => {
    warpnetService.getProfile.mockResolvedValue(bob);
    warpnetService.getTweets.mockImplementation(() => new Promise(() => {}));

    renderProfile('bob');

    expect(await screen.findByRole('heading', { name: 'Bob' })).toBeInTheDocument();
    expect(screen.queryByText(/tweeted yet/)).not.toBeInTheDocument();
    expect(screen.getAllByRole('status', { name: 'Loading' }).length).toBeGreaterThan(0);
  });

  it('fills bio and counts from the refreshed copy of another user', async () => {
    warpnetService.getProfile
      .mockResolvedValueOnce(bob)
      .mockResolvedValueOnce({ ...bob, bio: 'hello from bob', followers_count: 42 });

    renderProfile('bob');

    expect(await screen.findByText('hello from bob')).toBeInTheDocument();
    expect(screen.getByText('42')).toBeInTheDocument();
    await waitFor(() => expect(screen.queryAllByRole('status', { name: 'Loading' })).toHaveLength(0));
  });
});

describe('Profile.vue circle medal', () => {
  const bob = { id: 'bob', user_id: 'bob', username: 'Bob', created_at: '2025-12-01T10:00:00Z' };

  it('puts the medal right of the handle of someone in the circle', async () => {
    warpnetService.getProfile.mockResolvedValue(bob);
    warpnetService.isTrusted.mockResolvedValue(true);
    renderProfile('bob');

    const medal = await screen.findByRole('img', { name: 'In your circle' });
    expect(medal.parentElement.textContent).toMatch(/^\s*@bob/);
    expect(warpnetService.isTrusted).toHaveBeenCalledWith('bob');
  });

  it('shows no medal for a stranger or an unanswered lookup', async () => {
    for (const answer of [false, null]) {
      warpnetService.getProfile.mockResolvedValue(bob);
      warpnetService.isTrusted.mockResolvedValue(answer);
      const { unmount } = renderProfile('bob');
      await screen.findAllByText('Bob');
      await waitFor(() => expect(warpnetService.isTrusted).toHaveBeenCalled());
      await Promise.resolve();
      expect(screen.queryByRole('img', { name: 'In your circle' })).toBeNull();
      unmount();
      warpnetService.isTrusted.mockClear();
    }
  });

  it('does not ask about the owner\'s own profile', async () => {
    renderProfile('alice');
    // The background image is asked for right after the circle would be.
    await waitFor(() => expect(warpnetService.getImage).toHaveBeenCalled());
    expect(warpnetService.isTrusted).not.toHaveBeenCalled();
  });
});

describe('Profile.vue linked accounts', () => {
  const linked = [
    { platform: 'boosty', username: 'jane' },
    { platform: 'fansly', username: 'janef' },
    { platform: 'telegram', username: 'janechan' },
  ];
  const jane = { id: 'jane', user_id: 'jane', username: 'Jane', created_at: '2025-12-01T10:00:00Z', linked_accounts: linked };

  it('shows only the accounts the own node confirmed, and checks each once', async () => {
    warpnetService.getProfile.mockResolvedValue(jane);
    warpnetService.checkLinkedAccount.mockImplementation((userId, platform) =>
      platform === 'fansly'
        ? Promise.resolve({ emoji: '🍒', is_verified: false })
        : Promise.resolve({ emoji: '🌸', is_verified: true })
    );
    renderProfile('jane');

    const badge = await screen.findByTitle('Confirmed account boosty.to/jane');
    expect(badge.getAttribute('href')).toBe('https://boosty.to/jane');
    expect(badge.textContent.trim()).toBe('Boosty');
    const channel = await screen.findByTitle('Confirmed account t.me/janechan');
    expect(channel.getAttribute('href')).toBe('https://t.me/janechan');
    expect(channel.textContent.trim()).toBe('Telegram');
    await waitFor(() => expect(screen.queryAllByRole('status', { name: 'Loading' })).toHaveLength(0));
    expect(screen.queryByTitle('Confirmed account fansly.com/janef')).toBeNull();
    expect(warpnetService.checkLinkedAccount).toHaveBeenCalledWith('jane', 'boosty', 'jane');
    expect(warpnetService.checkLinkedAccount).toHaveBeenCalledTimes(3);
  });

  it('shows nothing when the check fails', async () => {
    warpnetService.getProfile.mockResolvedValue(jane);
    warpnetService.checkLinkedAccount.mockRejectedValue(new Error('linked account: account not found'));
    renderProfile('jane');

    await screen.findAllByText('Jane');
    await waitFor(() => expect(warpnetService.checkLinkedAccount).toHaveBeenCalledTimes(3));
    await Promise.resolve();
    expect(screen.queryByTitle(/Confirmed account/)).toBeNull();
  });
});

describe('Profile.vue disputed account', () => {
  it('warns when two nodes claimed the account after a login change', async () => {
    warpnetService.getProfile.mockResolvedValue({
      id: 'bob', user_id: 'bob', username: 'Bob', created_at: '2025-12-01T10:00:00Z', is_frozen: true,
    });
    renderProfile('bob');
    expect(await screen.findByText(/Two nodes claimed this account/, undefined, { timeout: 3000 })).toBeInTheDocument();
  });

  it('says nothing for an ordinary account', async () => {
    renderProfile();
    await screen.findByText('plain tweet', undefined, { timeout: 3000 });
    expect(screen.queryByText(/Two nodes claimed this account/)).not.toBeInTheDocument();
  });
});

describe('Profile.vue send message button', () => {
  const other = { id: 'bob', username: 'Bob', network: 'warpnet', created_at: '2025-12-01T10:00:00Z' };

  it('opens a chat with someone who does not follow the owner', async () => {
    warpnetService.getProfile.mockResolvedValue(other);
    warpnetService.createChat.mockResolvedValue({ id: 'alice:bob' });
    const push = vi.fn();

    renderProfile('bob', linkifyDirective, push);
    await fireEvent.click(await screen.findByRole('button', { name: 'Send message' }));

    await waitFor(() => expect(push).toHaveBeenCalledWith({
      name: 'Messages',
      params: { id: 'alice', chatId: 'alice:bob' },
    }));
    expect(warpnetService.createChat).toHaveBeenCalledWith('bob');
    expect(warpnetService.acceptChat).toHaveBeenCalledWith('bob');
  });

  it('is absent on the own profile', async () => {
    renderProfile();

    await screen.findByText('plain tweet');
    expect(screen.queryByRole('button', { name: 'Send message' })).toBeNull();
  });

  it('is absent on a bridged profile', async () => {
    warpnetService.getProfile.mockResolvedValue({ ...other, id: 'bob@mastodon.social', network: 'mastodon' });

    renderProfile('bob@mastodon.social');

    await screen.findByRole('button', { name: 'Follow' });
    expect(screen.queryByRole('button', { name: 'Send message' })).toBeNull();
  });
});
