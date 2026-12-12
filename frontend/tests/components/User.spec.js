import { describe, it, expect, beforeAll, afterAll, beforeEach, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getOwnerProfile: vi.fn(),
    getImage: vi.fn(),
    isFollowing: vi.fn(),
    isUserBlocked: vi.fn(),
    isUserMuted: vi.fn(),
  },
}));

import User from '@/components/User.vue';
import { warpnetService } from '@/service/service';

const renderUser = (user, push = vi.fn()) =>
  render(User, {
    props: { user },
    global: {
      mocks: { $router: { push } },
      stubs: { ConfirmDialog: true },
    },
  });

let logSpy;
beforeAll(() => {
  logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
});
afterAll(() => {
  logSpy.mockRestore();
});

beforeEach(() => {
  vi.clearAllMocks();
  warpnetService.getOwnerProfile.mockReturnValue({ user_id: 'owner' });
  warpnetService.getImage.mockResolvedValue('');
  warpnetService.isFollowing.mockResolvedValue(false);
  warpnetService.isUserBlocked.mockResolvedValue(false);
  warpnetService.isUserMuted.mockResolvedValue(false);
});

describe('User.vue bio', () => {
  it('decodes the entities a bridged bio arrives with', async () => {
    renderUser({
      id: 'eff@mastodon.social',
      username: 'EFF',
      network: 'mastodon',
      bio: 'We&#39;re the EFF &amp; friends',
    });

    expect(await screen.findByText("We're the EFF & friends")).toBeInTheDocument();
  });

  it('leaves a native bio exactly as typed', async () => {
    renderUser({ id: '01ARZ3NDEKTSV4RRFFQ69G5FAV', username: 'Alice', bio: 'Tom &amp; Jerry' });

    expect(await screen.findByText('Tom &amp; Jerry')).toBeInTheDocument();
  });
});

describe('User.vue row', () => {
  it('opens the profile from the name, not only the avatar', async () => {
    const push = vi.fn();
    renderUser({ id: 'alice-id', username: 'Alice' }, push);

    await fireEvent.click(await screen.findByText('Alice'));

    expect(push).toHaveBeenCalledWith({ name: 'Profile', params: { id: 'alice-id' } });
  });
});
