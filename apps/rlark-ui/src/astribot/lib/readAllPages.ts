export class RepeatedCursorError extends Error {}

// Every item of a list: each page's continue token asks for the next. A token that comes back would never end the read.
export async function readAllPages<Item>(
  readPage: (pageToken: string | undefined) => Promise<{ items: Item[]; continue?: string }>,
): Promise<Item[]> {
  const items: Item[] = [];
  const seenTokens = new Set<string>();
  let next: string | undefined;
  do {
    const page = await readPage(next);
    items.push(...page.items);
    next = page.continue;
    if (next && seenTokens.has(next)) throw new RepeatedCursorError("Repeated page cursor");
    if (next) seenTokens.add(next);
  } while (next);
  return items;
}
