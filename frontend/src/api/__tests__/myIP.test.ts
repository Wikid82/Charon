import { describe, expect, it } from 'vitest';

import { requireClientAddress } from '../myIP';

describe('requireClientAddress', () => {
  it('returns the response when the server reported an address', () => {
    const result = { ip: '203.0.113.9', source: 'direct' as const };
    expect(requireClientAddress(result)).toBe(result);
  });

  it('throws when the server reported no address', () => {
    expect(() => requireClientAddress({ ip: '', source: 'unknown' })).toThrow('no client address');
  });
});
