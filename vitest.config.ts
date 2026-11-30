import { defineConfig } from 'vitest/config';

export default defineConfig({
  test: {
    include: ['tests/**/*.test.ts'],
    environment: 'node',
    // Many suites drive real git repositories end to end. On a Windows CI
    // runner a single replan test takes 7-8s, past vitest's 5s default, and
    // a timed-out test then fails its cleanup with EBUSY on the temp repo.
    testTimeout: 60_000,
    hookTimeout: 60_000,
  },
});
