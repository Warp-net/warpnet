import { describe, it, expect, afterEach } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { t, tn, setLocale, locale, dateLocale } from '@/i18n';
import ru from '@/i18n/ru';

const SRC = resolve(__dirname, '../../src');

const walk = (dir) => readdirSync(dir).flatMap((name) => {
  const p = join(dir, name);
  if (statSync(p).isDirectory()) return name === 'i18n' || name === 'assets' ? [] : walk(p);
  return /\.(vue|js)$/.test(name) ? [p] : [];
});

const unescape = (s) => s.replace(/\\(['"`\\])/g, '$1');
const STR = String.raw`(['"\x60])((?:\\.|(?!\1)[^\\])*)\1`;
const T_CALL = new RegExp(String.raw`(?<![\w$.])(?:this\.)?\$?t\(\s*` + STR, 'g');
const TN_CALL = new RegExp(String.raw`(?<![\w$.])(?:this\.)?\$?tn\(\s*[^,]+?,\s*` + STR, 'g');

const collect = () => {
  const keys = new Map();
  const plurals = new Map();
  for (const file of walk(SRC)) {
    const src = readFileSync(file, 'utf8');
    for (const m of src.matchAll(T_CALL)) keys.set(unescape(m[2]), file);
    for (const m of src.matchAll(TN_CALL)) plurals.set(unescape(m[2]), file);
  }
  return { keys, plurals };
};

describe('i18n', () => {
  afterEach(() => setLocale('en'));

  it('falls back to the English key and interpolates params', () => {
    setLocale('en');
    expect(t('Settings')).toBe('Settings');
    expect(t('Hello {name}', { name: 'Bob' })).toBe('Hello Bob');
    expect(t('Tweet#noun')).toBe('Tweet');
    expect(dateLocale()).toBeUndefined();
    setLocale('ru');
    expect(dateLocale()).toBe('ru');
    expect(t('Tweet#noun')).toBe('Твит');
    expect(locale.value).toBe('ru');
    expect(t('Settings')).toBe('Настройки');
    expect(t('No such key {x}', { x: 1 })).toBe('No such key 1');
    expect(document.documentElement.lang).toBe('ru');
  });

  it('picks Russian plural forms', () => {
    setLocale('en');
    expect(tn(1, '{n} reply', '{n} replies')).toBe('1 reply');
    expect(tn(5, '{n} reply', '{n} replies')).toBe('5 replies');
    setLocale('ru');
    const forms = ru['{n} reply'];
    if (Array.isArray(forms)) {
      expect(tn(1, '{n} reply', '{n} replies')).toBe(forms[0].replace('{n}', '1'));
      expect(tn(3, '{n} reply', '{n} replies')).toBe(forms[1].replace('{n}', '3'));
      expect(tn(11, '{n} reply', '{n} replies')).toBe(forms[2].replace('{n}', '11'));
    }
  });

  it('has a Russian translation for every literal key used in src', () => {
    const { keys, plurals } = collect();
    const missing = [];
    for (const [key, file] of keys) {
      if (key.includes('${')) missing.push(`interpolated template literal in ${file}: ${key}`);
      else if (typeof ru[key] !== 'string') missing.push(`${file}: ${key}`);
    }
    for (const [key, file] of plurals) {
      if (!Array.isArray(ru[key]) || ru[key].length !== 3) missing.push(`plural ${file}: ${key}`);
    }
    expect(missing).toEqual([]);
  });
});
