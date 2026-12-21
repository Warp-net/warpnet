import { describe, it, expect } from 'vitest';
import { mount } from '@vue/test-utils';
import autogrow from '@/directives/autogrow.directive';

const LINE = 20;

const Field = {
  directives: { autogrow },
  props: ['text', 'other'],
  template: '<textarea :value="text" :title="other" v-autogrow></textarea>',
};

describe('autogrow directive', () => {
  it('follows text set from outside and leaves an unchanged field alone', async () => {
    Object.defineProperty(HTMLTextAreaElement.prototype, 'scrollHeight', {
      configurable: true,
      get() { return this.value.split('\n').length * LINE; },
    });
    try {
      const wrapper = mount(Field, { props: { text: 'a\nb\nc' } });
      const el = wrapper.element;
      expect(el.style.height).toBe('60px');

      await wrapper.setProps({ text: 'a' });
      expect(el.style.height).toBe('20px');

      el.style.height = '1px';
      await wrapper.setProps({ other: 'x' });
      expect(el.style.height).toBe('1px');
    } finally {
      delete HTMLTextAreaElement.prototype.scrollHeight;
    }
  });
});
