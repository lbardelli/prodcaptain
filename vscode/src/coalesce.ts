// Coalesces refreshes: one read at a time, and no request lost.

/**
 * Runs fn once at a time; calls made while it runs make one more run after
 * it. A call is never lost: running is cleared in the same step that sees no
 * call came in, so a later call always starts a run or makes one run again.
 */
export function coalesce(fn: () => Promise<void>): () => Promise<void> {
  let running: Promise<void> | undefined;
  let again = false;
  return async (): Promise<void> => {
    if (running) {
      again = true;
      return running;
    }
    running = (async () => {
      try {
        do {
          again = false;
          await fn();
        } while (again);
      } finally {
        running = undefined;
      }
    })();
    return running;
  };
}
