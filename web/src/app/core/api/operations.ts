import { type Operation, OperationSchema } from '@gen/fractal/v1/operation_pb';

import { type ApiClient, url } from './client';

const POLL_MS = 1000;

/**
 * Waits until an operation is done, asking every second; null if the caller no
 * longer wants to know.
 */
export async function finished(
  api: ApiClient,
  operation: Operation,
  stopped: () => boolean,
): Promise<Operation | null> {
  while (!operation.done) {
    await new Promise((resolve) => setTimeout(resolve, POLL_MS));
    if (stopped()) {
      return null;
    }
    operation = await api.get(OperationSchema, url`/v1/operations/${operation.id}`);
  }
  return operation;
}
