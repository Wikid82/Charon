import type { MyIPResponse } from './system';

/**
 * Returns the client address the server reported. An empty address is a failure: a form field must not be filled with
 * nothing, so the caller's catch shows its failure message instead.
 * @throws {Error} When the response carries no address
 */
export function requireClientAddress(result: MyIPResponse): MyIPResponse {
  if (!result.ip) {
    throw new Error('no client address');
  }
  return result;
}
