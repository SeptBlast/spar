/**
 * RingBuffer keeps the last `capacity` items pushed, oldest first. Pushes
 * are O(batch); reads by position are O(1). Every item ever pushed has a
 * monotonically increasing sequence number, so a consumer can keep
 * incremental indexes (a search filter) across evictions: items with
 * sequence below `firstSeq` have been dropped.
 */
export class RingBuffer<T> {
  readonly capacity: number
  private buf: (T | undefined)[]
  private head = 0
  private len = 0
  private pushed = 0

  constructor(capacity = 100_000) {
    if (!Number.isInteger(capacity) || capacity < 1) throw new RangeError('capacity must be a positive integer')
    this.capacity = capacity
    this.buf = new Array<T | undefined>(capacity)
  }

  push(items: T[]): void {
    const cap = this.capacity
    // Only the last `cap` items of an oversized batch can survive.
    const skip = Math.max(0, items.length - cap)
    this.pushed += skip
    for (let i = skip; i < items.length; i++) {
      const tail = (this.head + this.len) % cap
      this.buf[tail] = items[i]
      if (this.len < cap) this.len++
      else this.head = (this.head + 1) % cap
      this.pushed++
    }
  }

  /** The item at position i (0 = oldest kept), or undefined. */
  at(i: number): T | undefined {
    if (i < 0 || i >= this.len) return undefined
    return this.buf[(this.head + i) % this.capacity]
  }

  /** Sequence number of the oldest kept item. */
  get firstSeq(): number {
    return this.pushed - this.len
  }

  /** Sequence number the next pushed item will get. */
  get nextSeq(): number {
    return this.pushed
  }

  /** The item with sequence number seq, or undefined once evicted. */
  atSeq(seq: number): T | undefined {
    return this.at(seq - this.firstSeq)
  }

  toArray(): T[] {
    const out = new Array<T>(this.len)
    for (let i = 0; i < this.len; i++) out[i] = this.buf[(this.head + i) % this.capacity] as T
    return out
  }

  get length(): number {
    return this.len
  }

  clear(): void {
    this.buf = new Array<T | undefined>(this.capacity)
    this.head = 0
    this.len = 0
  }
}
