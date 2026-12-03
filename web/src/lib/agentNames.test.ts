import { describe, expect, it } from 'bun:test';
import { CUTE_AGENT_NAMES, generateAgentName } from './agentNames';

describe('CUTE_AGENT_NAMES', () => {
  it('contains at least 1,000 unique lowercase single words', () => {
    expect(CUTE_AGENT_NAMES.length).toBeGreaterThanOrEqual(1000);
    const unique = new Set(CUTE_AGENT_NAMES);
    expect(unique.size).toBe(CUTE_AGENT_NAMES.length);
    for (const word of CUTE_AGENT_NAMES) {
      expect(word).toMatch(/^[a-z]{3,11}$/);
    }
  });
});

describe('generateAgentName', () => {
  it('picks a curated lowercase single word by default', () => {
    const name = generateAgentName([], () => 0);
    expect(name).toBe(CUTE_AGENT_NAMES[0]);
    expect(name).toMatch(/^[a-z]+$/);
  });

  it('avoids existing names case-insensitively', () => {
    const first = CUTE_AGENT_NAMES[0];
    const second = CUTE_AGENT_NAMES[1];
    const name = generateAgentName([` ${first.toUpperCase()} `], () => 0);
    expect(name).toBe(second);
  });

  it('picks the only remaining curated word when all others are taken', () => {
    const target = CUTE_AGENT_NAMES[42];
    const taken = CUTE_AGENT_NAMES.filter((n) => n !== target);
    expect(generateAgentName(taken)).toBe(target);
  });

  it('falls back to a phonetic cute single word when all curated names are taken', () => {
    const generated = generateAgentName(CUTE_AGENT_NAMES, () => 0);
    expect(generated).toMatch(/^[a-z]+$/);
    expect(CUTE_AGENT_NAMES).not.toContain(generated);
  });

  it('still avoids collisions during phonetic fallback', () => {
    const firstFallback = generateAgentName(CUTE_AGENT_NAMES, () => 0);
    const secondFallback = generateAgentName(
      [...CUTE_AGENT_NAMES, firstFallback],
      () => 0,
    );
    expect(secondFallback).toMatch(/^[a-z]+$/);
    expect(secondFallback).not.toBe(firstFallback);
    expect(CUTE_AGENT_NAMES).not.toContain(secondFallback);
  });
});
