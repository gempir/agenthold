import { describe, expect, test } from 'bun:test';
import { gbOf } from './UsageMeter';

const GIB = 1024 ** 3;

describe('gbOf', () => {
  test('shows used and total in GB with one decimal at most', () => {
    expect(gbOf(0.55 * GIB, 7.8 * GIB)).toBe('0.6 / 7.8 GB');
    expect(gbOf(2 * GIB, 20 * GIB)).toBe('2 / 20 GB');
    expect(gbOf(120 * GIB, 500 * GIB)).toBe('120 / 500 GB');
  });
});
