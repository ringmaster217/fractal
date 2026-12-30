import { requestId } from './request-id';

describe('requestId', () => {
  it('is a version 4 UUID, and a new one each time', () => {
    const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
    const made = Array.from({ length: 20 }, requestId);
    for (const id of made) {
      expect(id).toMatch(uuid);
    }
    expect(new Set(made).size).toBe(made.length);
  });
});
