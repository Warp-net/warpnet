import { describe, it, expect } from 'vitest';
import { mount, flushPromises } from '@vue/test-utils';
import MediaTraceDialog from '@/components/MediaTraceDialog.vue';

describe('MediaTraceDialog', () => {
  it('asks until the uploader ticks the box and continues, then stays quiet for the session', async () => {
    const wrapper = mount(MediaTraceDialog);

    const declined = wrapper.vm.ask();
    await flushPromises();
    expect(wrapper.text()).toContain("If you want to stay anonymous, don't post photos or videos.");
    await wrapper.findAll('button').find(b => b.text() === 'Cancel').trigger('click');
    expect(await declined).toBe(false);
    expect(wrapper.text()).toBe('');

    const accepted = wrapper.vm.ask();
    await flushPromises();
    const proceed = wrapper.findAll('button').find(b => b.text() === 'Continue');
    expect(proceed.attributes('disabled')).toBeDefined();
    await proceed.trigger('click');
    expect(wrapper.text()).not.toBe('');

    await wrapper.find('input[type="checkbox"]').setValue(true);
    expect(proceed.attributes('disabled')).toBeUndefined();
    await proceed.trigger('click');
    expect(await accepted).toBe(true);

    expect(await wrapper.vm.ask()).toBe(true);
    await flushPromises();
    expect(wrapper.text()).toBe('');
  });
});
