import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';

vi.mock('@/service/service', () => ({ warpnetService: { getDeliveryStatuses: vi.fn() } }));

import { deliveryStatus, watchDelivery } from '@/lib/delivery';
import { warpnetService } from '@/service/service';

const answer = (statuses) => ({ statuses });

beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  vi.spyOn(console, 'warn').mockImplementation(() => {});
});
afterEach(() => {
  vi.useRealTimers();
});

describe('delivery status', () => {
  it('asks once for everything shown at the same time', async () => {
    warpnetService.getDeliveryStatuses.mockResolvedValue(answer({ a1: 'delivered', a2: 'expired' }));

    const stops = ['a1', 'a2', 'a3'].map((id) => watchDelivery(id));
    await vi.advanceTimersByTimeAsync(300);

    expect(warpnetService.getDeliveryStatuses).toHaveBeenCalledTimes(1);
    expect(warpnetService.getDeliveryStatuses).toHaveBeenCalledWith(['a1', 'a2', 'a3']);
    expect(deliveryStatus('a1')).toBe('delivered');
    expect(deliveryStatus('a2')).toBe('expired');
    expect(deliveryStatus('a3')).toBe('');

    await vi.advanceTimersByTimeAsync(5 * 60 * 1000);
    expect(warpnetService.getDeliveryStatuses).toHaveBeenCalledTimes(1);
    stops.forEach((stop) => stop());
  });

  it('keeps asking about a pending write until it settles', async () => {
    warpnetService.getDeliveryStatuses
      .mockResolvedValueOnce(answer({ b1: 'pending' }))
      .mockResolvedValueOnce(answer({ b1: 'pending' }))
      .mockResolvedValueOnce(answer({ b1: 'delivered' }));

    const stop = watchDelivery('b1');
    await vi.advanceTimersByTimeAsync(300);
    expect(deliveryStatus('b1')).toBe('pending');
    await vi.advanceTimersByTimeAsync(2000);
    await vi.advanceTimersByTimeAsync(4000);
    expect(deliveryStatus('b1')).toBe('delivered');

    await vi.advanceTimersByTimeAsync(5 * 60 * 1000);
    expect(warpnetService.getDeliveryStatuses).toHaveBeenCalledTimes(3);
    stop();
  });

  it('gives a fresh write a few chances to reach the queue', async () => {
    warpnetService.getDeliveryStatuses
      .mockResolvedValueOnce(answer({}))
      .mockResolvedValueOnce(answer({ c1: 'pending' }))
      .mockResolvedValue(answer({ c1: 'delivered' }));

    const stop = watchDelivery('c1', true);
    await vi.advanceTimersByTimeAsync(300);
    expect(deliveryStatus('c1')).toBe('');
    await vi.advanceTimersByTimeAsync(2000);
    expect(deliveryStatus('c1')).toBe('pending');
    await vi.advanceTimersByTimeAsync(4000);
    expect(deliveryStatus('c1')).toBe('delivered');
    stop();
  });

  it('stops asking when nothing shows the write', async () => {
    warpnetService.getDeliveryStatuses.mockResolvedValue(answer({ d1: 'pending' }));

    const stop = watchDelivery('d1');
    await vi.advanceTimersByTimeAsync(300);
    stop();
    await vi.advanceTimersByTimeAsync(5 * 60 * 1000);
    expect(warpnetService.getDeliveryStatuses).toHaveBeenCalledTimes(1);
  });

  it('forgets a settled status when the write is made again', async () => {
    warpnetService.getDeliveryStatuses
      .mockResolvedValueOnce(answer({ e1: 'delivered' }))
      .mockResolvedValueOnce(answer({ e1: 'pending' }));

    const first = watchDelivery('e1');
    await vi.advanceTimersByTimeAsync(300);
    first();
    expect(deliveryStatus('e1')).toBe('delivered');

    const again = watchDelivery('e1', true);
    expect(deliveryStatus('e1')).toBe('');
    await vi.advanceTimersByTimeAsync(300);
    expect(deliveryStatus('e1')).toBe('pending');
    again();
  });
});
