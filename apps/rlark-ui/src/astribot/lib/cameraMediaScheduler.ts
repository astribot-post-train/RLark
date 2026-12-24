export type StreamPriority = "pinned" | "card";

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
};

function setActive(entry: Entry, active: boolean) {
  if (active === entry.active) return;
  entry.active = active;
  entry.onChange(active);
}

// Grants a page's robots their live places: the higher priority first, then who asked first.
export class CameraMediaScheduler {
  private sequence = 0;
  private readonly entries = new Map<string, Entry>();

  constructor(private maxLiveStreams: number) {}

  // Asks for a place; onChange says when it is granted and taken away. Returns what gives it back. Asking again under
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
    this.maxLiveStreams = limit;
    this.assign();
  }

  activeIds() {
    return [...this.entries.values()].filter((entry) => entry.active).map((entry) => entry.id);
  }

  private assign() {
    const candidates = [...this.entries.values()].sort(
      (a, b) => priorityRank[b.priority] - priorityRank[a.priority] || a.order - b.order,
    );
    const winners = new Set(candidates.slice(0, this.maxLiveStreams));
    for (const entry of this.entries.values()) setActive(entry, winners.has(entry));
  }
}

// Which robots play live on the page; the page sets how many may at once.
export const cameraMediaScheduler = new CameraMediaScheduler(3);
