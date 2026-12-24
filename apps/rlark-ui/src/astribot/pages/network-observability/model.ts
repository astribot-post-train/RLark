export function textWidth(text: string, fontSize: number): number {
  let width = 0;
  for (const char of text) {
    width += char.codePointAt(0)! > 0xff ? fontSize : fontSize * 0.6;
  }
  return width;
}

/** The text, or as much of its beginning as fits before an ellipsis. */
export function fitLabel(
  text: string,
  maxWidth: number,
  fontSize: number,
): string {
  if (maxWidth <= 0) return "";
  if (textWidth(text, fontSize) <= maxWidth) return text;
  const ellipsis = "…";
  if (textWidth(ellipsis, fontSize) > maxWidth) return "";
  const chars = [...text];
  let lo = 0;
  let hi = chars.length;
  while (lo < hi) {
    const mid = Math.ceil((lo + hi) / 2);
    const candidate = chars.slice(0, mid).join("") + ellipsis;
    if (textWidth(candidate, fontSize) <= maxWidth) lo = mid;
    else hi = mid - 1;
  }
  return chars.slice(0, lo).join("") + ellipsis;
}
