// The object URLs of the frames shown on an <img>, or without one by the caller. The last but one lives on while the
// browser decodes its replacement.
export function frameURLs(image?: HTMLImageElement | null) {
  let url = "";
  let previousUrl = "";
  return {
    show(next: string) {
      if (image) image.src = next;
      if (previousUrl) URL.revokeObjectURL(previousUrl);
      previousUrl = url;
      url = next;
    },
    // Clears the image and hands over its last URL, "" when it showed none.
    release() {
      if (previousUrl) URL.revokeObjectURL(previousUrl);
      image?.removeAttribute("src");
      return url;
    },
  };
}

// The rate of the distinct frames since it was last taken; null while no frame has come.
export function frameRate() {
  let frames = 0;
  let since = 0;
  return {
    count(at: number) {
      if (since) frames++;
      else since = at;
    },
    take() {
      if (!since) return null;
      const now = performance.now();
      const rate = (frames * 1000) / (now - since);
      frames = 0;
      since = now;
      return rate;
    },
    reset() {
      frames = 0;
      since = 0;
    },
  };
}
