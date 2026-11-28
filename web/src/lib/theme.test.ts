import { afterEach, expect, test } from 'bun:test';
import { stubGlobal } from '../test-setup';
import { getTheme, restoreTheme } from './theme';

afterEach(() => {
  delete document.documentElement.dataset.theme;
});

test('restores the saved light theme before app rendering', () => {
  localStorage.setItem('agenthold.theme', 'light');
  restoreTheme();
  expect(getTheme()).toBe('light');
});

test('uses dark when there is no saved theme', () => {
  restoreTheme();
  expect(getTheme()).toBe('dark');
});

test('starts with the default theme when storage is unavailable', () => {
  stubGlobal('localStorage', {
    getItem() {
      throw new DOMException('Storage is unavailable', 'SecurityError');
    },
  });
  expect(() => restoreTheme()).not.toThrow();
  expect(getTheme()).toBe('dark');
});
