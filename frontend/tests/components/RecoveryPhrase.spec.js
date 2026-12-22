import { describe, it, expect } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/vue';
import RecoveryPhrase from '@/components/RecoveryPhrase.vue';

const WORDS = 'legal winner thank year wave sausage worth useful legal winner thank yellow'.split(' ');

const fillCheckedWords = async (pick) => {
  for (const input of screen.getAllByLabelText(/Word #\d+/)) {
    const n = Number(input.closest('label').textContent.match(/Word #(\d+)/)[1]);
    await fireEvent.update(input, pick(n));
  }
};

describe('RecoveryPhrase', () => {
  it('shows every word in order and asks for three of them', () => {
    render(RecoveryPhrase, { props: { phrase: WORDS.join(' ') } });

    const items = screen.getAllByRole('listitem');
    expect(items).toHaveLength(12);
    expect(items[0]).toHaveTextContent('1.legal');
    expect(screen.getAllByLabelText(/Word #\d+/)).toHaveLength(3);
  });

  it('confirms only once the asked words match', async () => {
    const { emitted } = render(RecoveryPhrase, { props: { phrase: WORDS.join(' ') } });
    const confirm = screen.getByRole('button', { name: 'I wrote them down' });

    await fillCheckedWords(() => 'zoo');
    expect(confirm).toBeDisabled();

    await fillCheckedWords((n) => ` ${WORDS[n - 1].toUpperCase()} `);
    expect(confirm).toBeEnabled();
    await fireEvent.click(confirm);
    expect(emitted().confirmed).toHaveLength(1);
  });
});
