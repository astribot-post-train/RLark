export type StreamPriority = "dialog" | "pinned" | "card";

type Entry = {
  id: string;
  priority: StreamPriority;
  order: number;
  onChange: (granted: boolean) => void;
  active: boolean;
};

const priorityRank: Record<StreamPriority, number> = {
  card: 0,
  pinned: 1,
  dialog: 2,
};

function setActive(entry: Entry, active: boolean) {
  if (active === entry.active) return;
  entry.active = active;
  entry.onChange(active);
}

// Grants a page's cameras their live streams: the higher priority first, then who asked first.
export class CameraMediaScheduler {
  private sequence = 0;
  private readonly entries = new Map<string, Entry>();

  constructor(private maxLiveStreams: number) {}

  // Asks for a stream; onChange says when it is granted and taken away. Returns what gives it back. Asking again under
  // the same id replaces the earlier request and keeps its place.
  acquire(id: string, priority: StreamPriority, onChange: (granted: boolean) => void): () => void {
    const existing = this.entries.get(id);
    const entry = { id, priority, order: existing?.order ?? this.sequence++, onChange, active: false };
    this.entries.set(id, entry);
    if (existing) setActive(existing, false);
    this.assign();
    return () => {
      if (this.entries.get(id) !== entry) return;
      this.entries.delete(id);
      setActive(entry, false);
      this.assign();
    };
  }

  promote(id: string, priority: StreamPriority) {
    const entry = this.entries.get(id);
    if (!entry) return;
    entry.priority = priority;
    this.assign();
  }

  setMaxLiveStreams(limit: number) {
    this.maxLiveStreams = Math.max(0, Math.floor(limit));
    this.assign();
  }

  getStats() {
    const active = [...this.entries.values()].filter((entry) => entry.active);
    return {
      activeCount: active.length,
      maxLiveStreams: this.maxLiveStreams,
      queuedCount: this.entries.size - active.length,
      activeIds: active.map((entry) => entry.id),
    };
  }

  private assign() {
    const candidates = [...this.entries.values()].sort(
      (a, b) => priorityRank[b.priority] - priorityRank[a.priority] || a.order - b.order,
    );
    const winners = new Set(candidates.slice(0, this.maxLiveStreams));
    for (const entry of this.entries.values()) setActive(entry, winners.has(entry));
  }
}

// Pages set the JPEG scheduler's limit as they open; WHEP, a pilot, keeps to its three sessions.
export const cameraMediaScheduler = new CameraMediaScheduler(3);
export const cameraWhepScheduler = new CameraMediaScheduler(3);

// When a card asks for its next still: spread around baseMs, so the cards of a wall do not all ask at once.
export function nextSnapshotDelayMs(baseMs = 5000, jitterMs = 1500, random = Math.random): number {
  return Math.max(1500, Math.round(baseMs + (random() * 2 - 1) * jitterMs));
}
