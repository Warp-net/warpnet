import {describe, it, expect, vi} from 'vitest';
import {createOsNotifier, notificationLink} from '@/lib/os-notifications';

const START = Date.parse('2026-12-07T10:00:00Z');
const at = (minutes) => new Date(START + minutes * 60000).toISOString();

const notifier = ({away = true, unfamiliar = []} = {}) => {
  const show = vi.fn();
  const onNotifications = createOsNotifier({
    show,
    isAway: () => away,
    isUnfamiliar: async (id) => unfamiliar.includes(id),
    now: () => START,
  });
  return {show, onNotifications};
};

describe('os notifications', () => {
  it('shows a new message and a new reply once while the window is away', async () => {
    const {show, onNotifications} = notifier();
    const resp = {notifications: [
      {id: 'm1', type: 'message', actor_id: 'bob', created_at: at(1)},
      {id: 'r1', type: 'reply', actor_id: 'ann', tweet_id: 't1', user_id: 'me', created_at: at(2)},
      {id: 'f1', type: 'follow', actor_id: 'cid', created_at: at(3)},
    ]};
    await onNotifications(resp);
    await onNotifications(resp);
    expect(show.mock.calls.map(([n]) => n.id)).toEqual(['m1', 'r1']);
  });

  it('stays quiet about old, read and visible-window notifications', async () => {
    const {show, onNotifications} = notifier({away: false});
    await onNotifications({notifications: [{id: 'm2', type: 'message', actor_id: 'bob', created_at: at(1)}]});
    const away = notifier();
    await away.onNotifications({notifications: [
      {id: 'old', type: 'message', actor_id: 'bob', created_at: at(-5)},
      {id: 'read', type: 'reply', actor_id: 'bob', created_at: at(1), is_read: true},
    ]});
    expect(show).not.toHaveBeenCalled();
    expect(away.show).not.toHaveBeenCalled();
  });

  it('leaves messages from unfamiliar people to the message requests', async () => {
    const {show, onNotifications} = notifier({unfamiliar: ['eve']});
    await onNotifications({notifications: [
      {id: 'm3', type: 'message', actor_id: 'eve', created_at: at(1)},
      {id: 'r3', type: 'reply', actor_id: 'eve', tweet_id: 't3', created_at: at(1)},
    ]});
    expect(show.mock.calls.map(([n]) => n.id)).toEqual(['r3']);
  });

  it('links a reply to the tweet and a message to the chats', () => {
    expect(notificationLink({type: 'reply', tweet_id: 't 1', user_id: 'me'})).toBe('/tweets/t%201?u=me');
    expect(notificationLink({type: 'message', actor_id: 'bob'})).toBe('/messages');
  });
});
