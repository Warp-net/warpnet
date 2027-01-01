import { describe, it, expect, beforeEach, vi } from 'vitest';

vi.mock('@/lib/transport', () => ({
  Call: vi.fn(),
  ConsumePendingDeepLink: vi.fn(),
  IsFirstRun: vi.fn(() => false),
  IsDesktop: vi.fn(() => false),
}));

import { warpnetService, PRIVATE_GET_NOTIFICATIONS, PRIVATE_POST_NOTIFICATION_READ } from '@/service/service';
import { Call } from '@/lib/transport';

beforeEach(() => {
  vi.clearAllMocks();
  vi.spyOn(warpnetService, 'getOwnerProfile').mockReturnValue({ user_id: 'owner1', node_id: 'node-owner' });
});

describe('markMessageNotificationsRead', () => {
  it('reads messages older than the first page and leaves the rest unread', async () => {
    Call.mockImplementation(({ path }) => Promise.resolve({
      body: path === PRIVATE_GET_NOTIFICATIONS
        ? {
          cursor: 'older',
          unread_count: 2,
          unread_messages: [{ id: 'm1', type: 'message', is_read: false }],
          notifications: [{ id: 'f1', type: 'follow', is_read: false }],
        }
        : {},
    }));
    await warpnetService.getNotifications(true);
    const seen = vi.fn();
    const unsubscribe = warpnetService.subscribeNotifications(seen);

    await warpnetService.markMessageNotificationsRead();
    unsubscribe();

    const marked = Call.mock.calls.map(([r]) => r).filter((r) => r.path === PRIVATE_POST_NOTIFICATION_READ);
    expect(marked.map((r) => r.body.notification_id)).toEqual(['m1']);
    expect(seen).toHaveBeenLastCalledWith(expect.objectContaining({ unread_count: 1, unread_messages: [] }));
  });
});
