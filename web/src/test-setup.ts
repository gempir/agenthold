import * as matchers from '@testing-library/jest-dom/matchers';
import type { QueryClient } from '@tanstack/react-query';
import { cleanup, configure } from '@testing-library/react';
import { afterEach, expect } from 'bun:test';
import { clearSessionCache } from '@/lib/sessionCache';

expect.extend(matchers);
configure({ asyncUtilTimeout: 3000 });

declare module 'bun:test' {
  // Module augmentation adds the DOM matchers to Bun's existing interface.
  // eslint-disable-next-line @typescript-eslint/no-empty-object-type
  interface Matchers<T> extends Omit<
    matchers.TestingLibraryMatchers<
      ReturnType<typeof expect.stringContaining>,
      T
    >,
    'toBeEmpty'
  > {}
}

const globals = new Map<string, PropertyDescriptor | undefined>();
const queryClients = new Set<QueryClient>();

export function trackQueryClient(qc: QueryClient): QueryClient {
  queryClients.add(qc);
  return qc;
}

export function stubGlobal(name: string, value: unknown) {
  if (!globals.has(name))
    globals.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
  Object.defineProperty(globalThis, name, {
    configurable: true,
    writable: true,
    value,
  });
}

afterEach(() => {
  cleanup();
  clearSessionCache();
  for (const qc of queryClients) {
    void qc.cancelQueries();
    qc.clear();
  }
  queryClients.clear();
  try {
    localStorage.clear();
  } catch {
    // no storage in this test
  }
  for (const [name, descriptor] of globals) {
    if (descriptor) Object.defineProperty(globalThis, name, descriptor);
    else Reflect.deleteProperty(globalThis, name);
  }
  globals.clear();
});
