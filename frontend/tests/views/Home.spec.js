import { describe, it, expect, beforeAll, afterAll, beforeEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor, createEvent } from '@testing-library/vue';
import { reactive } from 'vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getOwnerProfile: vi.fn(),
    getProfile: vi.fn(),
    getImage: vi.fn(),
    getMyTimeline: vi.fn(),
    getCursor: vi.fn(),
    setCursor: vi.fn(),
    listFollowingIds: vi.fn(),
    getUserTweetsPage: vi.fn(),
    applyHomeFilters: vi.fn(),
    isUserBlocked: vi.fn(),
    isUserMuted: vi.fn(),
    consumePendingDeepLink: vi.fn(),
    getNodeInfo: vi.fn(),
    createTweet: vi.fn(),
    turnWalletOn: vi.fn(),
    uploadImage: vi.fn(),
    uploadVideo: vi.fn(),
  },
}));

// jsdom never decodes a video, so the poster capture would only wait out its timeout.
const { askMediaNotice } = vi.hoisted(() => ({ askMediaNotice: vi.fn(() => Promise.resolve(true)) }));
vi.mock('@/components/MediaTraceDialog.vue', () => ({
  default: { name: 'MediaTraceDialog', template: '<i />', methods: { ask: () => askMediaNotice() } },
}));

vi.mock('@/lib/video', async (importOriginal) => ({
  ...(await importOriginal()),
  captureVideoPoster: vi.fn().mockResolvedValue(null),
  checkVideoLength: vi.fn().mockResolvedValue(null),
}));

import Home from '@/views/Home.vue';
import { warpnetService } from '@/service/service';
import { toastState } from '@/lib/toast';
import { captureVideoPoster } from '@/lib/video';

const scrollDirective = { mounted() {}, updated() {}, unmounted() {} };

const tweetsStub = {
  props: ['tweets'],
  template: '<div><article v-for="t in tweets" :key="t.id">{{ t.text }}</article></div>',
};

const renderHome = (query = {}) =>
  render(Home, {
    global: {
      mocks: {
        $router: { push: vi.fn() },
        $route: { query },
      },
      directives: { scroll: scrollDirective },
      stubs: {
        SideNav: true,
        DefaultRightBar: { template: '<aside><slot /></aside>' },
        Loader: true,
        InfoOverlay: true,
        AltTextModal: true,
        ImportTweetsModal: true,
        EmojiPicker: true,
        Tweets: tweetsStub,
      },
    },
  });

const wTweet = (id, iso) => ({
  id,
  user_id: 'owner1',
  text: `warpnet ${id}`,
  created_at: iso,
  network: 'warpnet',
});
const mTweet = (id, iso) => ({
  id: `https://mastodon.social/statuses/${id}`,
  user_id: 'bob@mastodon.social',
  text: `mastodon ${id}`,
  created_at: iso,
  network: 'mastodon',
});

let logSpy, errSpy, warnSpy;
beforeAll(() => {
  logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
  errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
  warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {});
  Element.prototype.scrollIntoView = vi.fn();
});
afterAll(() => {
  logSpy.mockRestore();
  errSpy.mockRestore();
  warnSpy.mockRestore();
});

beforeEach(() => {
  vi.clearAllMocks();
  warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'owner1', username: 'Owner', network: 'testnet', wallet: true });
  warpnetService.getProfile.mockResolvedValue({ id: 'owner1', username: 'Owner' });
  warpnetService.getImage.mockResolvedValue('');
  warpnetService.getMyTimeline.mockResolvedValue([]);
  warpnetService.getCursor.mockReturnValue('end');
  warpnetService.listFollowingIds.mockResolvedValue([]);
  warpnetService.getUserTweetsPage.mockResolvedValue({ tweets: [], cursor: 'end' });
  warpnetService.applyHomeFilters.mockImplementation(async (tweets) => tweets);
  warpnetService.isUserBlocked.mockResolvedValue(false);
  warpnetService.isUserMuted.mockResolvedValue(false);
  warpnetService.consumePendingDeepLink.mockResolvedValue(null);
  warpnetService.getNodeInfo.mockResolvedValue({});
});

describe('Home unified timeline', () => {
  it('keeps the plain path when no fediverse account is followed', async () => {
    warpnetService.getMyTimeline.mockResolvedValue([wTweet('w1', '2026-01-02T10:00:00Z')]);
    warpnetService.listFollowingIds.mockResolvedValue(['01ARZ3NDEKTSV4RRFFQ69G5FAV']);

    renderHome();

    await waitFor(() => expect(screen.getByText('warpnet w1')).toBeInTheDocument());
    expect(warpnetService.getUserTweetsPage).not.toHaveBeenCalled();
  });

  it('interleaves followed Mastodon posts with the local timeline by date', async () => {
    warpnetService.getMyTimeline.mockResolvedValue([
      wTweet('w1', '2026-01-03T10:00:00Z'),
      wTweet('w2', '2026-01-01T10:00:00Z'),
    ]);
    warpnetService.listFollowingIds.mockResolvedValue([
      '01ARZ3NDEKTSV4RRFFQ69G5FAV',
      'bob@mastodon.social',
    ]);
    warpnetService.getUserTweetsPage.mockResolvedValue({
      tweets: [mTweet('m1', '2026-01-02T10:00:00Z')],
      cursor: 'end',
    });

    renderHome();

    await waitFor(() => expect(screen.getByText('mastodon m1')).toBeInTheDocument());
    const rows = screen.getAllByRole('article').map((el) => el.textContent.trim());
    expect(rows).toEqual(['warpnet w1', 'mastodon m1', 'warpnet w2']);
    expect(warpnetService.getUserTweetsPage).toHaveBeenCalledWith(
      expect.objectContaining({ userId: 'bob@mastodon.social' }),
    );
  });

  it('still renders the local timeline when the bridged source fails', async () => {
    warpnetService.getMyTimeline.mockResolvedValue([wTweet('w1', '2026-01-02T10:00:00Z')]);
    warpnetService.listFollowingIds.mockResolvedValue(['bob@mastodon.social']);
    warpnetService.getUserTweetsPage.mockRejectedValue(new Error('gateway down'));

    renderHome();

    await waitFor(() => expect(screen.getByText('warpnet w1')).toBeInTheDocument());
  });

  it('does not let the poll resurface stale warpnet tweets displaced by mastodon rows', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    try {
      warpnetService.getMyTimeline
        // initial page: the merged view will hold w1 + m1
        .mockResolvedValueOnce([wTweet('w1', '2026-01-05T10:00:00Z')])
        // first poll: 'stale' is unseen but OLDER than w1 — a tweet the
        // mastodon rows displaced off the merged first page
        .mockResolvedValueOnce([
          wTweet('w1', '2026-01-05T10:00:00Z'),
          wTweet('stale', '2026-01-03T10:00:00Z'),
        ])
        // later polls: a genuinely new tweet
        .mockResolvedValue([
          wTweet('fresh', '2026-01-06T10:00:00Z'),
          wTweet('w1', '2026-01-05T10:00:00Z'),
        ]);
      warpnetService.listFollowingIds.mockResolvedValue(['bob@mastodon.social']);
      warpnetService.getUserTweetsPage.mockResolvedValue({
        tweets: [mTweet('m1', '2026-01-04T10:00:00Z')],
        cursor: 'end',
      });

      renderHome();
      await waitFor(() => expect(screen.getByText('mastodon m1')).toBeInTheDocument());
      // The local page now paints before created() finishes; let it settle
      // (register the poll timer) before advancing the fake clock.
      await new Promise((r) => setTimeout(r, 0));

      vi.advanceTimersByTime(10000);
      await waitFor(() => expect(warpnetService.getMyTimeline).toHaveBeenCalledTimes(2));
      await new Promise((r) => setTimeout(r, 0));
      expect(screen.queryByText('warpnet stale')).not.toBeInTheDocument();

      vi.advanceTimersByTime(10000);
      await waitFor(() => expect(screen.getByText('warpnet fresh')).toBeInTheDocument());
      expect(screen.queryByText('warpnet stale')).not.toBeInTheDocument();
      const rows = screen.getAllByRole('article').map((el) => el.textContent.trim());
      expect(rows[0]).toBe('warpnet fresh');
    } finally {
      vi.useRealTimers();
    }
  });

  it('keeps the poll quiet when mastodon rows fill the whole first page', async () => {
    // Followed Mastodon accounts out-post the local network: page 1 holds no
    // warpnet rows at all. The 10s poll must still not resurface the stale
    // warpnet backlog on top — the reference is the merger's warpnet source,
    // not the visible feed.
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    try {
      warpnetService.getMyTimeline.mockResolvedValue([
        wTweet('w1', '2026-01-01T10:00:00Z'),
        wTweet('w2', '2026-01-01T09:00:00Z'),
      ]);
      warpnetService.listFollowingIds.mockResolvedValue(['bob@mastodon.social']);
      warpnetService.getUserTweetsPage.mockResolvedValue({
        tweets: Array.from({ length: 20 }, (_, n) =>
          mTweet(`m${n}`, `2026-01-02T10:${String(59 - n).padStart(2, '0')}:00Z`)),
        cursor: 'end',
      });

      renderHome();
      await waitFor(() => expect(screen.getByText('mastodon m0')).toBeInTheDocument());
      // The local page now paints before created() finishes; let the merged
      // replacement and the poll-timer registration settle.
      await new Promise((r) => setTimeout(r, 0));
      expect(screen.queryByText('warpnet w1')).not.toBeInTheDocument();

      vi.advanceTimersByTime(10000);
      await waitFor(() => expect(warpnetService.getMyTimeline).toHaveBeenCalledTimes(2));
      await new Promise((r) => setTimeout(r, 0));

      // stale warpnet rows stay off the top; the scroll path will emit them
      const rows = screen.getAllByRole('article').map((el) => el.textContent.trim());
      expect(rows[0]).toBe('mastodon m0');
      expect(screen.queryByText('warpnet w1')).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it('drops boosts that echo the owner’s own federated tweet', async () => {
    warpnetService.getMyTimeline.mockResolvedValue([wTweet('w1', '2026-01-03T10:00:00Z')]);
    warpnetService.listFollowingIds.mockResolvedValue(['bob@mastodon.social']);
    warpnetService.getUserTweetsPage.mockResolvedValue({
      tweets: [
        mTweet('m1', '2026-01-02T10:00:00Z'),
        {
          id: 'https://gw.ts.net/users/owner1/statuses/w9',
          user_id: 'owner1@gw.ts.net',
          text: 'my own tweet echoed back',
          created_at: '2026-01-04T10:00:00Z',
          network: 'mastodon',
          retweeted_by: 'bob@mastodon.social',
        },
      ],
      cursor: 'end',
    });

    renderHome();

    await waitFor(() => expect(screen.getByText('mastodon m1')).toBeInTheDocument());
    expect(screen.queryByText('my own tweet echoed back')).not.toBeInTheDocument();
  });

  it('leaves blocked and muted bridged handles out of the fan-out', async () => {
    warpnetService.getMyTimeline.mockResolvedValue([wTweet('w1', '2026-01-02T10:00:00Z')]);
    warpnetService.listFollowingIds.mockResolvedValue([
      'bob@mastodon.social',
      'spammer@bad.social',
    ]);
    warpnetService.isUserBlocked.mockImplementation(async (id) => id === 'spammer@bad.social');
    warpnetService.getUserTweetsPage.mockResolvedValue({ tweets: [], cursor: 'end' });

    renderHome();

    await waitFor(() => expect(screen.getByText('warpnet w1')).toBeInTheDocument());
    await waitFor(() => expect(warpnetService.getUserTweetsPage).toHaveBeenCalled());
    const handles = warpnetService.getUserTweetsPage.mock.calls.map((c) => c[0].userId);
    expect(handles).toContain('bob@mastodon.social');
    expect(handles).not.toContain('spammer@bad.social');
  });
});

describe('Home first paint under hanging elements', () => {
  it('renders the local timeline without waiting for the owner profile assets', async () => {
    warpnetService.getProfile.mockImplementation(() => new Promise(() => {}));
    warpnetService.getMyTimeline.mockResolvedValue([wTweet('w1', '2026-01-02T10:00:00Z')]);

    renderHome();

    expect(await screen.findByText('warpnet w1')).toBeInTheDocument();
  });

  it('paints the local page while a bridged source hangs', async () => {
    warpnetService.getMyTimeline.mockResolvedValue([wTweet('w1', '2026-01-02T10:00:00Z')]);
    warpnetService.listFollowingIds.mockResolvedValue(['bob@mastodon.social']);
    warpnetService.getUserTweetsPage.mockImplementation(() => new Promise(() => {}));

    renderHome();

    expect(
      await screen.findByText('warpnet w1', undefined, { timeout: 3000 }),
    ).toBeInTheDocument();
  });
});

describe('Home composer watchers', () => {
  it('clamps the composer to 2048 bytes', async () => {
    renderHome();
    const box = await screen.findByLabelText('Compose a tweet');

    await fireEvent.update(box, 'щ'.repeat(1100));

    await waitFor(() => expect(box.value).toBe('щ'.repeat(1024)));
  });

  it('attaches an image pasted into the composer', async () => {
    warpnetService.uploadImage.mockResolvedValue('img-key');
    renderHome();
    const box = await screen.findByLabelText('Compose a tweet');
    const shot = new File(['png'], 'shot.png', { type: 'image/png' });

    await fireEvent.paste(box, { clipboardData: { files: [shot], types: ['Files'] } });

    await waitFor(() => expect(warpnetService.uploadImage).toHaveBeenCalledWith(expect.stringMatching(/^data:image\/png;base64,/)));
    expect(screen.getByAltText('Image preview')).toBeInTheDocument();
  });

  it('drops pasted media when the trace notice is declined', async () => {
    askMediaNotice.mockResolvedValueOnce(false);
    renderHome();
    const box = await screen.findByLabelText('Compose a tweet');

    await fireEvent.paste(box, { clipboardData: { files: [new File(['png'], 'shot.png', { type: 'image/png' })], types: ['Files'] } });

    await waitFor(() => expect(askMediaNotice).toHaveBeenCalled());
    expect(warpnetService.uploadImage).not.toHaveBeenCalled();
    expect(screen.queryByAltText('Image preview')).toBeNull();
  });

  describe('with object URLs', () => {
    const { createObjectURL, revokeObjectURL } = URL;
    beforeAll(() => {
      URL.createObjectURL = vi.fn(() => 'blob:clip');
      URL.revokeObjectURL = vi.fn();
    });
    afterAll(() => {
      URL.createObjectURL = createObjectURL;
      URL.revokeObjectURL = revokeObjectURL;
    });

    const pasteClip = async () => {
      renderHome();
      const box = await screen.findByLabelText('Compose a tweet');
      const clip = new File(['mp4'], 'clip.mp4', { type: 'video/mp4' });
      await fireEvent.paste(box, { clipboardData: { files: [clip], types: ['Files'] } });
      await waitFor(() => expect(captureVideoPoster).toHaveBeenCalled());
      return box;
    };

    it('attaches a pasted video but uploads it only when the tweet is posted', async () => {
      warpnetService.uploadVideo.mockResolvedValue({ key: 'video-key', thumbnailKey: '' });
      warpnetService.createTweet.mockResolvedValue({ id: 't1' });
      const box = await pasteClip();

      expect(warpnetService.uploadVideo).not.toHaveBeenCalled();
      await fireEvent.update(box, 'watch this');
      await fireEvent.click(screen.getByRole('button', { name: 'Tweet' }));

      await waitFor(() => expect(warpnetService.createTweet).toHaveBeenCalledWith(
        expect.objectContaining({ text: 'watch this', videoKey: 'video-key' }),
      ));
      expect(warpnetService.uploadVideo).toHaveBeenCalledWith(expect.stringMatching(/^data:video\/mp4;base64,/), '');
      expect(warpnetService.uploadImage).not.toHaveBeenCalled();
    });

    it('sends the captured frame along with the video when posting', async () => {
      captureVideoPoster.mockResolvedValueOnce('data:image/jpeg;base64,BBBB');
      warpnetService.uploadVideo.mockResolvedValue({ key: 'video-key', thumbnailKey: 'poster-key' });
      warpnetService.createTweet.mockResolvedValue({ id: 't1' });
      const box = await pasteClip();

      expect(screen.queryByText(/can't play this video/)).not.toBeInTheDocument();
      expect(warpnetService.uploadImage).not.toHaveBeenCalled();
      await fireEvent.update(box, 'watch this');
      await fireEvent.click(screen.getByRole('button', { name: 'Tweet' }));

      await waitFor(() => expect(warpnetService.createTweet).toHaveBeenCalledWith(
        expect.objectContaining({ imageKeys: ['poster-key'], videoKey: 'video-key' }),
      ));
      expect(warpnetService.uploadVideo).toHaveBeenCalledWith(expect.stringMatching(/^data:video\/mp4;base64,/), 'data:image/jpeg;base64,BBBB');
      expect(warpnetService.uploadImage).not.toHaveBeenCalled();
    });

    it('warns when the browser cannot decode the picked video', async () => {
      await pasteClip();

      expect(await screen.findByText(/can't play this video/)).toBeInTheDocument();
    });

    it('keeps the draft and its video when the upload fails', async () => {
      warpnetService.uploadVideo.mockRejectedValue(new Error('video is too large: 36 MiB is the maximum'));
      const box = await pasteClip();

      await fireEvent.update(box, 'watch this');
      await fireEvent.click(screen.getByRole('button', { name: 'Tweet' }));

      await waitFor(() => expect(warpnetService.uploadVideo).toHaveBeenCalled());
      expect(warpnetService.createTweet).not.toHaveBeenCalled();
      expect(box.value).toBe('watch this');
      expect(screen.getByTitle('Remove video')).toBeInTheDocument();
    });
  });

  it('focuses the composer when arriving with ?compose', async () => {
    renderHome({ compose: '1' });
    const box = await screen.findByLabelText('Compose a tweet');

    await waitFor(() => expect(document.activeElement).toBe(box));
  });
});

describe('Home composer file drop', () => {
  const dropInput = (container) => container.querySelector('input[type="file"][aria-hidden="true"]');

  it('catches files dragged in from a file manager with a native file input', async () => {
    warpnetService.uploadImage.mockResolvedValue('img-key');
    const { container } = renderHome();
    const box = await screen.findByLabelText('Compose a tweet');
    const input = dropInput(container);
    expect(input).not.toBeVisible();

    await fireEvent.dragEnter(box, { dataTransfer: { types: ['text/uri-list', 'text/html'] } });
    expect(input).toBeVisible();

    // WebKitGTK hides the files from the drop event, so the drag over the input
    // and the drop are left to it.
    const over = createEvent.dragOver(input, { dataTransfer: { types: ['text/uri-list'] } });
    await fireEvent(input, over);
    expect(over.defaultPrevented).toBe(false);
    const drop = createEvent.drop(input, { dataTransfer: { types: ['text/uri-list'], files: [], getData: () => '' } });
    await fireEvent(input, drop);
    expect(drop.defaultPrevented).toBe(false);
    const shot = new File(['png'], 'shot.png', { type: 'image/png' });
    Object.defineProperty(input, 'files', { value: [shot], configurable: true });
    await fireEvent.change(input);

    await waitFor(() => expect(warpnetService.uploadImage).toHaveBeenCalledWith(expect.stringMatching(/^data:image\/png;base64,/)));
    expect(input).not.toBeVisible();
  });

  it('cancels a dragged link so the app does not navigate to it', async () => {
    const { container } = renderHome();
    const box = await screen.findByLabelText('Compose a tweet');
    const input = dropInput(container);

    await fireEvent.dragEnter(box, { dataTransfer: { types: ['text/plain', 'text/uri-list'] } });
    const drop = createEvent.drop(input, {
      dataTransfer: { types: ['text/plain', 'text/uri-list'], files: [], getData: () => 'https://example.com\r\n' },
    });
    await fireEvent(input, drop);

    expect(drop.defaultPrevented).toBe(true);
    expect(input).not.toBeVisible();
  });

  it('leaves a drag that carries files to the drop event', async () => {
    const { container } = renderHome();
    const box = await screen.findByLabelText('Compose a tweet');

    await fireEvent.dragEnter(box, { dataTransfer: { types: ['Files'] } });

    expect(dropInput(container)).not.toBeVisible();
  });
});

describe('Home composer height', () => {
  it('follows the text as it grows and shrinks', async () => {
    renderHome();
    const field = await screen.findByLabelText('Compose a tweet');
    let contentHeight = 240;
    Object.defineProperty(field, 'scrollHeight', { get: () => contentHeight });

    await fireEvent.update(field, 'line\n'.repeat(10));
    await waitFor(() => expect(field.style.height).toBe('240px'));

    contentHeight = 60;
    await fireEvent.update(field, '');
    await waitFor(() => expect(field.style.height).toBe('60px'));
  });
});

describe('Home sponsored composer', () => {
  it('asks to turn the wallet on before a tweet can be sponsored', async () => {
    const owner = { user_id: 'owner1', username: 'Owner', network: 'testnet', wallet: false };
    warpnetService.getOwnerProfile.mockReturnValue(owner);
    warpnetService.turnWalletOn.mockResolvedValue({ enabled: true });
    renderHome();
    await screen.findByLabelText('Compose a tweet');

    await fireEvent.click(screen.getByRole('button', { name: 'Sponsored tweet' }));
    expect(await screen.findByText('Turn on the wallet?')).toBeInTheDocument();
    expect(screen.queryByLabelText('Price')).not.toBeInTheDocument();

    await fireEvent.click(screen.getByRole('button', { name: 'Turn on' }));

    expect(await screen.findByLabelText('Price')).toBeInTheDocument();
    expect(warpnetService.turnWalletOn).toHaveBeenCalledTimes(1);
  });

  it('keeps the tweet free when the owner keeps the wallet off', async () => {
    warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'owner1', username: 'Owner', network: 'testnet', wallet: false });
    renderHome();
    await screen.findByLabelText('Compose a tweet');

    await fireEvent.click(screen.getByRole('button', { name: 'Sponsored tweet' }));
    await fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }));

    await waitFor(() => expect(screen.queryByText('Turn on the wallet?')).not.toBeInTheDocument());
    expect(screen.queryByLabelText('Price')).not.toBeInTheDocument();
    expect(warpnetService.turnWalletOn).not.toHaveBeenCalled();
  });

  it('offers a sponsored tweet on the production network', async () => {
    warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'owner1', username: 'Owner', network: 'warpnet', wallet: true });
    renderHome();
    await screen.findByLabelText('Compose a tweet');
    await fireEvent.click(screen.getByRole('button', { name: 'Sponsored tweet' }));
    expect(screen.getByLabelText('Price')).toBeInTheDocument();
  });

  it('offers no sponsored tweet on a local network', async () => {
    warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'owner1', username: 'Owner', network: 'devnet', wallet: true });
    renderHome();
    await screen.findByLabelText('Compose a tweet');
    expect(screen.queryByRole('button', { name: 'Sponsored tweet' })).not.toBeInTheDocument();
  });

  const composeSponsored = async (price) => {
    renderHome();
    const box = await screen.findByLabelText('Compose a tweet');
    await fireEvent.update(box, 'members only');
    await fireEvent.click(screen.getByRole('button', { name: 'Sponsored tweet' }));
    await fireEvent.update(screen.getByLabelText('Price'), price);
    return box;
  };

  it.each([
    '-1', '1.2.3', '1,5', '1e5', '.5', '5.', 'abc', '0', '0.0000001',
    '1000000.000001', '9007199254.740993', '9223372036854.775807', '99999999999999999999999',
  ])('refuses %s as a price', async (price) => {
    await composeSponsored(price);
    expect(screen.getByRole('button', { name: 'Tweet' })).toBeDisabled();
    expect(screen.getByText('Enter an amount above zero and up to 1,000,000 USDT, with at most 6 decimals.')).toBeInTheDocument();
  });

  it.each([
    ['0.000001', '1'],
    [' 2 ', '2000000'],
    ['007.5', '7500000'],
    ['1000000', '1000000000000'],
  ])('sends %s as %s base units', async (price, units) => {
    warpnetService.createTweet.mockResolvedValue({ id: 't1' });
    await composeSponsored(price);
    await fireEvent.click(screen.getByRole('button', { name: 'Tweet' }));
    await waitFor(() => expect(warpnetService.createTweet).toHaveBeenCalledWith(expect.objectContaining({ price: units })));
  });

  it('tells the author that the buyer also pays the network, whatever the price', async () => {
    await composeSponsored('0.5');
    expect(screen.getByTestId('sponsored-network-fee')).toHaveTextContent('about 30 TRX per purchase');
    expect(screen.getByRole('button', { name: 'Tweet' })).toBeEnabled();
  });

  it('holds the post until the price is one the wallet can charge', async () => {
    await composeSponsored('0');
    const post = screen.getByRole('button', { name: 'Tweet' });
    expect(screen.getByRole('img', { name: 'Locked tweet' })).toBeInTheDocument();
    expect(post).toBeDisabled();

    await fireEvent.update(screen.getByLabelText('Price'), '1.1234567');
    expect(post).toBeDisabled();

    await fireEvent.update(screen.getByLabelText('Price'), '1.5');
    expect(post).toBeEnabled();
  });

  it('sends the price in token base units and clears the draft once posted', async () => {
    warpnetService.createTweet.mockResolvedValue({ id: 't1' });
    const box = await composeSponsored('1.5');

    await fireEvent.click(screen.getByRole('button', { name: 'Tweet' }));

    await waitFor(() => expect(box.value).toBe(''));
    expect(warpnetService.createTweet).toHaveBeenCalledWith(
      expect.objectContaining({ text: 'members only', price: '1500000' }),
    );
    expect(screen.queryByLabelText('Price')).not.toBeInTheDocument();
  });

  it('keeps polls and sponsorship apart, since the node refuses a priced poll', async () => {
    renderHome();
    await screen.findByLabelText('Compose a tweet');
    const lock = screen.getByRole('button', { name: 'Sponsored tweet' });
    const poll = screen.getByRole('button', { name: 'Add poll' });

    await fireEvent.click(lock);
    expect(poll).toBeDisabled();

    await fireEvent.click(lock);
    await fireEvent.click(poll);
    expect(lock).toBeDisabled();
  });

  it('keeps the draft and says why when the node cannot take it', async () => {
    const reason = "Your node can't publish sponsored tweets yet.";
    warpnetService.createTweet.mockRejectedValue(new Error(reason));
    const box = await composeSponsored('2');

    await fireEvent.click(screen.getByRole('button', { name: 'Tweet' }));

    await waitFor(() => expect(toastState.items.map((t) => t.message)).toContain(reason));
    expect(box.value).toBe('members only');
    expect(screen.getByLabelText('Price').value).toBe('2');
  });
});

// The 10s poll only prepends tweets it has not seen, so a row already on
// screen keeps the counters it was rendered with — a like or a vote landing
// from another client never shows up. Clicking Home stamps ?refresh, and that
// has to reload the first page outright.
describe('Home manual refresh', () => {
  it('reloads the first page when ?refresh changes', async () => {
    const query = reactive({});
    warpnetService.getMyTimeline.mockResolvedValue([wTweet('w1', '2026-01-02T10:00:00Z')]);

    renderHome(query);
    await waitFor(() => expect(screen.getByText('warpnet w1')).toBeInTheDocument());
    expect(warpnetService.getMyTimeline).toHaveBeenCalledTimes(1);

    query.refresh = '1700000000000';

    await waitFor(() => expect(warpnetService.getMyTimeline).toHaveBeenCalledTimes(2));
  });

  it('replaces rows already on screen rather than only prepending', async () => {
    const query = reactive({});
    const stale = { ...wTweet('w1', '2026-01-02T10:00:00Z'), text: 'warpnet stale' };
    const fresh = { ...wTweet('w1', '2026-01-02T10:00:00Z'), text: 'warpnet fresh' };
    warpnetService.getMyTimeline.mockResolvedValue([stale]);

    renderHome(query);
    await waitFor(() => expect(screen.getByText('warpnet stale')).toBeInTheDocument());

    warpnetService.getMyTimeline.mockResolvedValue([fresh]);
    query.refresh = '1700000000000';

    await waitFor(() => expect(screen.getByText('warpnet fresh')).toBeInTheDocument());
    expect(screen.queryByText('warpnet stale')).not.toBeInTheDocument();
  });

  it('reloads again on a second, different stamp', async () => {
    const query = reactive({});
    warpnetService.getMyTimeline.mockResolvedValue([wTweet('w1', '2026-01-02T10:00:00Z')]);

    renderHome(query);
    await waitFor(() => expect(screen.getByText('warpnet w1')).toBeInTheDocument());

    // Wait for each reload to land before asking for the next one: a stamp
    // arriving mid-reload is dropped on purpose.
    warpnetService.getMyTimeline.mockResolvedValue([wTweet('w2', '2026-01-02T11:00:00Z')]);
    query.refresh = '1700000000000';
    await waitFor(() => expect(screen.getByText('warpnet w2')).toBeInTheDocument());

    warpnetService.getMyTimeline.mockResolvedValue([wTweet('w3', '2026-01-02T12:00:00Z')]);
    query.refresh = '1700000000001';
    await waitFor(() => expect(screen.getByText('warpnet w3')).toBeInTheDocument());

    expect(warpnetService.getMyTimeline).toHaveBeenCalledTimes(3);
  });

  it('ignores a cleared stamp', async () => {
    const query = reactive({ refresh: '1700000000000' });
    warpnetService.getMyTimeline.mockResolvedValue([wTweet('w1', '2026-01-02T10:00:00Z')]);

    renderHome(query);
    await waitFor(() => expect(warpnetService.getMyTimeline).toHaveBeenCalledTimes(1));

    query.refresh = '';
    await new Promise((r) => setTimeout(r, 0));

    expect(warpnetService.getMyTimeline).toHaveBeenCalledTimes(1);
  });
});
