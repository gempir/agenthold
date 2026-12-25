import { describe, expect, it } from 'bun:test';
import { CUTE_AGENT_NAMES, generateAgentName } from './agentNames';

describe('CUTE_AGENT_NAMES', () => {});

describe('generateAgentName', () => {
  it('avoids existing names case-insensitively', () => {
    const first = CUTE_AGENT_NAMES[0];
    const second = CUTE_AGENT_NAMES[1];
    const name = generateAgentName([` ${first.toUpperCase()} `], () => 0);
    expect(name).toBe(second);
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
