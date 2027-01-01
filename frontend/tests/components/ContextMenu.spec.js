import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/vue';

const clipboard = vi.hoisted(() => ({ canRead: true, text: 'pasted' }));

vi.mock('@/lib/clipboard', () => ({ copyText: vi.fn(async () => true) }));
vi.mock('@/lib/transport', () => ({
  CanReadClipboard: () => clipboard.canRead,
  ReadClipboard: vi.fn(async () => clipboard.text),
  SaveFile: vi.fn(async () => true),
}));

import ContextMenu from '@/components/ContextMenu.vue';
import { copyText } from '@/lib/clipboard';
import { SaveFile } from '@/lib/transport';

const labels = () => screen.queryAllByRole('menuitem').map((el) => el.textContent);
const add = (html) => {
  const el = document.createElement('div');
  el.dataset.fixture = '';
  el.innerHTML = html;
  document.body.appendChild(el);
  return el.firstElementChild;
};

beforeEach(() => {
  vi.clearAllMocks();
  clipboard.canRead = true;
  clipboard.text = 'pasted';
  document.execCommand = vi.fn(() => true);
  // jsdom has no layout: every selection covers this box.
  Range.prototype.getClientRects = () => [{ left: 0, right: 100, top: 0, bottom: 20 }];
  window.getSelection().removeAllRanges();
  render(ContextMenu);
});
afterEach(() => {
  delete document.execCommand;
  delete Range.prototype.getClientRects;
  document.querySelectorAll('[data-fixture]').forEach((el) => el.remove());
});

describe('ContextMenu', () => {
  it('stays away from empty space', async () => {
    const event = new MouseEvent('contextmenu', { bubbles: true, cancelable: true });
    await fireEvent(add('<div>plain</div>'), event);

    expect(event.defaultPrevented).toBe(false);
    expect(screen.queryByRole('menu')).toBeNull();
  });

  it('cuts the selected part of a field', async () => {
    const field = add('<textarea>hello world</textarea>');
    field.setSelectionRange(0, 5);

    await fireEvent.contextMenu(field);
    expect(labels()).toEqual(['Cut', 'Copy', 'Paste', 'Select all']);
    await fireEvent.click(screen.getByText('Cut'));

    await waitFor(() => expect(document.execCommand).toHaveBeenCalledWith('delete'));
    expect(copyText).toHaveBeenCalledWith('hello');
    expect(document.activeElement).toBe(field);
    expect(screen.queryByRole('menu')).toBeNull();
  });

  it('keeps the text when it could not be copied', async () => {
    copyText.mockResolvedValueOnce(false);
    const field = add('<textarea>hello</textarea>');
    field.select();

    await fireEvent.contextMenu(field);
    await fireEvent.click(screen.getByText('Cut'));
    await new Promise((r) => setTimeout(r));

    expect(document.execCommand).not.toHaveBeenCalled();
  });

  it('pastes the clipboard text into the field', async () => {
    const field = add('<input type="text">');

    await fireEvent.contextMenu(field);
    await fireEvent.click(screen.getByText('Paste'));

    await waitFor(() => expect(document.execCommand).toHaveBeenCalledWith('insertText', false, 'pasted'));
    expect(document.activeElement).toBe(field);
  });

  it('hides Paste when the page cannot read the clipboard', async () => {
    clipboard.canRead = false;

    await fireEvent.contextMenu(add('<input type="text">'));

    expect(labels()).toEqual(['Cut', 'Copy', 'Select all']);
  });

  it('never copies a password', async () => {
    const field = add('<input type="password" value="secret">');
    field.select();

    await fireEvent.contextMenu(field);

    expect(screen.getByText('Cut')).toBeDisabled();
    expect(screen.getByText('Copy')).toBeDisabled();
  });

  it('copies selected text only from under the pointer', async () => {
    const text = add('<p>hello world</p>');
    window.getSelection().selectAllChildren(text);

    await fireEvent.contextMenu(text, { clientX: 300, clientY: 300 });
    expect(screen.queryByRole('menu')).toBeNull();

    await fireEvent.contextMenu(text, { clientX: 10, clientY: 10 });
    expect(labels()).toEqual(['Copy']);
    await fireEvent.click(screen.getByText('Copy'));
    expect(copyText).toHaveBeenCalledWith('hello world');
  });

  it('leaves a long press on a touch screen alone', async () => {
    const event = new MouseEvent('contextmenu', { bubbles: true, cancelable: true });
    event.pointerType = 'touch';
    await fireEvent(add('<input type="text">'), event);

    expect(screen.queryByRole('menu')).toBeNull();
  });

  it('opens and copies an external link, but only opens an internal one', async () => {
    await fireEvent.contextMenu(add('<a href="https://example.com/a">x</a>'));
    expect(labels()).toEqual(['Open', 'Copy link']);
    await fireEvent.click(screen.getByText('Copy link'));
    expect(copyText).toHaveBeenCalledWith('https://example.com/a');

    const internal = add('<a href="/search">x</a>');
    const onClick = vi.fn((e) => e.preventDefault());
    internal.addEventListener('click', onClick);
    await fireEvent.contextMenu(internal);
    expect(labels()).toEqual(['Open']);
    await fireEvent.click(screen.getByText('Open'));
    expect(onClick).toHaveBeenCalledOnce();
  });

  it('saves a posted picture, but not the app artwork', async () => {
    await fireEvent.contextMenu(add('<img src="/default_profile.png">'));
    expect(screen.queryByRole('menu')).toBeNull();

    await fireEvent.contextMenu(add('<img src="data:image/jpeg;base64,aGk=">'));
    expect(labels()).toEqual(['Save image']);
    await fireEvent.click(screen.getByText('Save image'));

    await waitFor(() => expect(SaveFile).toHaveBeenCalledOnce());
    const [name, blob] = SaveFile.mock.calls[0];
    expect(name).toMatch(/^warpnet-\d+\.jpg$/);
    expect(blob.type).toBe('image/jpeg');
    expect(await blob.text()).toBe('hi');
  });

  it('shows what a component offers and yields to one that handled the event', async () => {
    const run = vi.fn();
    const row = add('<div><button>heart</button><p>text</p></div>');
    row.addEventListener('contextmenu', (e) => { e.menuItems = [{ label: 'Reply', run }]; });
    const heart = row.querySelector('button');
    heart.addEventListener('contextmenu', (e) => e.preventDefault());

    await fireEvent.contextMenu(heart);
    expect(screen.queryByRole('menu')).toBeNull();

    await fireEvent.contextMenu(row.querySelector('p'));
    await fireEvent.click(screen.getByText('Reply'));
    expect(run).toHaveBeenCalledOnce();
  });

  it('takes the keys while open and closes on Escape', async () => {
    const field = add('<input type="text">');
    field.focus();
    const seen = vi.fn();
    window.addEventListener('keydown', seen);
    window.addEventListener('keyup', seen);
    await fireEvent.contextMenu(field);

    const enter = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true });
    await fireEvent(field, enter);
    expect(enter.defaultPrevented).toBe(true);
    await fireEvent.keyDown(document.activeElement, { key: 'Escape' });
    await fireEvent.keyUp(document.activeElement, { key: 'Escape' });

    expect(screen.queryByRole('menu')).toBeNull();
    expect(seen).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(field);
    await fireEvent.keyDown(field, { key: 'a' });
    expect(seen).toHaveBeenCalledOnce();
    window.removeEventListener('keydown', seen);
    window.removeEventListener('keyup', seen);
  });

  it('walks the enabled items with the arrows', async () => {
    await fireEvent.contextMenu(add('<input type="text" value="x">'));

    await fireEvent.keyDown(document.activeElement, { key: 'ArrowDown' });
    expect(document.activeElement).toHaveTextContent('Paste');
    await fireEvent.keyDown(document.activeElement, { key: 'ArrowUp' });
    expect(document.activeElement).toHaveTextContent('Select all');
  });

  it('closes on a click outside and on scroll', async () => {
    for (const leave of [fireEvent.click, fireEvent.wheel]) {
      await fireEvent.contextMenu(add('<input type="text">'));
      await leave(screen.getByTestId('context-menu-backdrop'));
      expect(screen.queryByRole('menu')).toBeNull();
    }
  });
});
