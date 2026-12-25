/** The first n characters as a person counts them: an emoji or an accented letter is never split. */
export function cutText(s: string, n: number): string {
  let out = "";
  for (const { segment } of new Intl.Segmenter().segment(s)) {
    if (n-- <= 0) break;
    out += segment;
  }
  return out;
}
