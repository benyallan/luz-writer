// ULID generation for ids created in the frontend (compositions, export profiles, ...).

const CROCKFORD = '0123456789ABCDEFGHJKMNPQRSTVWXYZ'

/** A new canonical ULID (26 chars, Crockford base32), the id format Go validates. */
export function newUlid(now: number = Date.now()): string {
  let time = ''
  let t = now
  for (let i = 0; i < 10; i++) {
    time = CROCKFORD[t % 32] + time
    t = Math.floor(t / 32)
  }
  const bytes = new Uint8Array(16)
  crypto.getRandomValues(bytes)
  let rand = ''
  for (let i = 0; i < 16; i++) rand += CROCKFORD[(bytes[i] ?? 0) % 32]
  return time + rand
}
