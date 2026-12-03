import {describe, it, expect, vi} from 'vitest';
import {flushPromises} from '@vue/test-utils';
import linkify from '@/directives/linkify.directive';
import {warpnetService} from '@/service/service';

vi.mock('@/service/service', () => ({
    warpnetService: {getProfile: vi.fn()},
}));

const render = (text) => {
    const el = document.createElement('p');
    el.textContent = text;
    linkify.mounted(el, {instance: null});
    return el;
};

describe('linkify mentions', () => {
    it('shows a user_id mention as the username linking to the profile', async () => {
        warpnetService.getProfile.mockResolvedValue({user_id: '01M3J6Y3V6YX180AP0PMZ6B3D4', username: 'Vadim'});

        const el = render('@01M3J6Y3V6YX180AP0PMZ6B3D4 This new app reminds me of SSB');
        await flushPromises();

        const link = el.querySelector('a');
        expect(link.getAttribute('href')).toBe('/01M3J6Y3V6YX180AP0PMZ6B3D4');
        expect(link.textContent).toBe('@Vadim');
        expect(warpnetService.getProfile).toHaveBeenCalledWith('01M3J6Y3V6YX180AP0PMZ6B3D4');
    });

    it('sends a username mention to people search', async () => {
        const el = render('hi @alice');
        await flushPromises();

        const link = el.querySelector('a');
        expect(link.getAttribute('href')).toBe('/search?q=alice&m=People');
        expect(link.textContent).toBe('@alice');
    });
});
