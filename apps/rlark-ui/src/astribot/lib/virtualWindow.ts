// The rows of a long list that are in view, with overscan more on each side, and where they start.
export function computeVirtualWindow({
  totalCount,
  scrollTop,
  viewportHeight,
  rowHeight,
  overscan = 5,
}: {
  totalCount: number;
  scrollTop: number;
  viewportHeight: number;
  rowHeight: number;
  overscan?: number;
}) {
  const inList = (index: number) => Math.min(totalCount, Math.max(0, index));
  const startIndex = inList(Math.floor(scrollTop / rowHeight) - overscan);
  const endIndex = inList(Math.ceil((scrollTop + viewportHeight) / rowHeight) + overscan);
  return {
    startIndex,
    endIndex,
    offsetTop: startIndex * rowHeight,
    totalHeight: totalCount * rowHeight,
  };
}
