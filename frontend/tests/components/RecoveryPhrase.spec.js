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

  it('checks by position, so a repeated word in the wrong place does not pass', async () => {
    const phrase = [...Array(23).fill('abandon'), 'art'].join(' ');
    const { emitted } = render(RecoveryPhrase, { props: { phrase } });
    const confirm = screen.getByRole('button', { name: 'I wrote them down' });

    await fillCheckedWords(() => 'abandon');
    const asksForTheLast = screen.getAllByLabelText(/Word #\d+/).some(
      (input) => input.closest('label').textContent.includes('Word #24'),
    );
    if (asksForTheLast) {
      expect(confirm).toBeDisabled();
    }
    await fillCheckedWords((n) => (n === 24 ? 'art' : 'abandon'));
    expect(confirm).toBeEnabled();
    await fireEvent.click(confirm);
    expect(emitted().confirmed).toHaveLength(1);
  });

  it('asks for three different words in order, for every 24-word phrase', () => {
    for (let i = 0; i < 50; i++) {
      const { unmount } = render(RecoveryPhrase, { props: { phrase: Array.from({ length: 24 }, (_, k) => `w${k}`).join(' ') } });
      const asked = screen.getAllByLabelText(/Word #\d+/).map(
        (input) => Number(input.closest('label').textContent.match(/Word #(\d+)/)[1]),
      );
      expect(asked).toHaveLength(3);
      expect(new Set(asked).size).toBe(3);
      expect([...asked].sort((a, b) => a - b)).toEqual(asked);
      expect(Math.min(...asked)).toBeGreaterThanOrEqual(1);
      expect(Math.max(...asked)).toBeLessThanOrEqual(24);
      unmount();
    }
  });

  it('does not always ask for the same words', () => {
    const seen = new Set();
    for (let i = 0; i < 30; i++) {
      const { unmount } = render(RecoveryPhrase, { props: { phrase: Array.from({ length: 24 }, (_, k) => `w${k}`).join(' ') } });
      seen.add(screen.getAllByLabelText(/Word #\d+/).map((input) => input.closest('label').textContent).join('|'));
      unmount();
    }
    expect(seen.size).toBeGreaterThan(1);
  });

  it('copes with phrases shorter than three words instead of looping forever', async () => {
    for (const phrase of ['solo', 'two words']) {
      const { emitted, unmount } = render(RecoveryPhrase, { props: { phrase } });
      const words = phrase.split(' ');
      expect(screen.getAllByLabelText(/Word #\d+/)).toHaveLength(words.length);
      await fillCheckedWords((n) => words[n - 1]);
      await fireEvent.click(screen.getByRole('button', { name: 'I wrote them down' }));
      expect(emitted().confirmed).toHaveLength(1);
      unmount();
    }
  });

  it('splits a phrase full of odd spacing into clean words', () => {
    render(RecoveryPhrase, { props: { phrase: '\n  legal\t\twinner \n thank  ' } });
    const items = screen.getAllByRole('listitem');
    expect(items).toHaveLength(3);
    expect(items[2]).toHaveTextContent('3.thank');
  });

  it('does not take a word split by a space or glued to the next', async () => {
    render(RecoveryPhrase, { props: { phrase: WORDS.join(' ') } });
    const confirm = screen.getByRole('button', { name: 'I wrote them down' });

    await fillCheckedWords((n) => WORDS[n - 1].slice(0, 2) + ' ' + WORDS[n - 1].slice(2));
    expect(confirm).toBeDisabled();
    await fillCheckedWords((n) => WORDS[n - 1] + (WORDS[n] || ''));
    expect(confirm).toBeDisabled();
  });

  it('never fills the checks in for the user or lets the browser remember them', () => {
    render(RecoveryPhrase, { props: { phrase: WORDS.join(' ') } });
    for (const input of screen.getAllByLabelText(/Word #\d+/)) {
      expect(input).toHaveValue('');
      expect(input).toHaveAttribute('autocomplete', 'off');
    }
    expect(screen.getByRole('button', { name: 'I wrote them down' })).toBeDisabled();
  });
});
