// Where in the hall a robot stands: "row-number" as 2-3, five places to a row, counted from the first of row 1.
export const PLACES_PER_ROW = 5;

// The place the robot read off the tags on its hands.
export const seenPlace = (labels?: Record<string, string>) => labels?.["rlark.io/place"] ?? "";
// That, or for a robot that has read none the one people set.
export const robotPlace = (labels?: Record<string, string>) =>
  seenPlace(labels) || (labels?.["rlark.io/robot-place"] ?? "");

export function placeIndex(place: string): number | undefined {
  if (!place) return undefined;
  const [row, number] = place.split("-").map(Number);
  return (row - 1) * PLACES_PER_ROW + number - 1;
}

const placeAt = (index: number) => `${Math.floor(index / PLACES_PER_ROW) + 1}-${(index % PLACES_PER_ROW) + 1}`;

// A place on the page: its robot, or none; elsewhere is its robot when that is on another page.
export interface PlaceCell<T> { place: string; item?: T; elsewhere?: T }

// The page's robots laid out as they stand, from the row of its first to the row of its last, with a cell for every place
// between; robots without a place come after, and so does a second one at a place. Robots is all of the cluster's, of which the page holds some.
export function placeCells<T>(page: T[], robots: T[], placeOf: (item: T) => string) {
  const standing = new Map<number, T>();
  for (const item of robots) {
    const index = placeIndex(placeOf(item));
    if (index !== undefined && !standing.has(index)) standing.set(index, item);
  }
  const stands = (item: T) => standing.get(placeIndex(placeOf(item)) ?? -1) === item;
  const indexes = page.filter(stands).map((item) => placeIndex(placeOf(item))!);
  const cells: PlaceCell<T>[] = [];
  if (indexes.length) {
    const rowOf = (index: number) => Math.floor(index / PLACES_PER_ROW);
    const atStart = Math.min(...indexes) === Math.min(...standing.keys());
    const first = atStart ? 0 : rowOf(Math.min(...indexes)) * PLACES_PER_ROW;
    const end = (rowOf(Math.max(...indexes)) + 1) * PLACES_PER_ROW;
    for (let index = first; index < end; index++) {
      const robot = standing.get(index);
      cells.push({ place: placeAt(index), ...(robot && (page.includes(robot) ? { item: robot } : { elsewhere: robot })) });
    }
  }
  return { cells, rest: page.filter((item) => !stands(item)) };
}
