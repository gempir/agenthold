import { describe, expect, test } from 'bun:test';
import { gbOf, hottest, loadOf, type Reading } from './UsageMeter';

const GIB = 1024 ** 3;

describe('gbOf', () => {
  test('shows used and total in GB with one decimal at most', () => {
    expect(gbOf(0.55 * GIB, 7.8 * GIB)).toBe('0.6 / 7.8 GB');
    expect(gbOf(2 * GIB, 20 * GIB)).toBe('2 / 20 GB');
    expect(gbOf(120 * GIB, 500 * GIB)).toBe('120 / 500 GB');
  });
});

const r = (key: Reading['key'], pct: number): Reading => ({
  key,
  label: key,
  short: key,
  pct,
  value: '',
  detail: '',
  history: [],
});

describe('hottest', () => {
  test('shows the CPU unless something else is under load', () => {
    expect(hottest([r('cpu', 12), r('mem', 60), r('disk', 40)])?.key).toBe(
      'cpu',
    );
    expect(hottest([r('cpu', 12), r('mem', 85), r('disk', 40)])?.key).toBe(
      'mem',
    );
    expect(hottest([r('cpu', 90), r('mem', 85), r('disk', 97)])?.key).toBe(
      'disk',
    );
    expect(hottest([])).toBeUndefined();
  });
  test('turns amber at 80% and red at 95%', () => {
    expect(loadOf(79)).toBe('calm');
    expect(loadOf(80)).toBe('warn');
    expect(loadOf(95)).toBe('hot');
  });
});
