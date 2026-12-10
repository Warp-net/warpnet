import { describe, it, expect, vi } from 'vitest';

vi.mock('@/service/service', () => ({ warpnetService: {} }));

import chatRequests from '@/lib/chat-requests.mixin';

const view = (listedChats, unfamiliarUsers, showRequests = null) => {
  const vm = { listedChats, unfamiliarUsers, showRequests, active: null };
  for (const [name, get] of Object.entries(chatRequests.computed)) {
    Object.defineProperty(vm, name, { get: get.bind(vm) });
  }
  return vm;
};

describe('chat requests', () => {
  const empty = { id: 'a', other_user_id: 'stranger', last_message: '' };
  const written = { id: 'b', other_user_id: 'other', last_message: 'hi' };
  const friend = { id: 'c', other_user_id: 'friend', last_message: '' };
  const unfamiliar = { stranger: true, other: true, friend: false };

  it('leaves an unfamiliar chat without messages out of the requests', () => {
    const vm = view([empty, written, friend], unfamiliar, true);
    expect(vm.requestChats).toEqual([written]);
    expect(vm.visibleChats).toEqual([written]);
  });

  it('keeps unfamiliar chats out of the main list', () => {
    const vm = view([empty, written, friend], unfamiliar, false);
    expect(vm.visibleChats).toEqual([friend]);
  });
});
