export function extract(value, selection = false) {
  const input = selection
    ? (value || '').replace(/[,;](?=https?:\/\/)/gi, ' ').match(/(?<![\w+.-])(?:[a-z][\w+.-]*:)*[a-z][\w+.-]*:\/\/[^\s<>"，。；：、！？「」【】（）《》“”‘’]+/gi) || []
    : value ? [value] : [];
  const urls = new Set();
  let invalid = 0;
  for (let raw of input) {
    if (selection) {
      raw = raw.replace(/[.,;:!?'…]+$/, '');
      for (const [open, close] of ['()', '[]', '{}']) {
        const extra = raw.split(close).length - raw.split(open).length;
        if (extra > 0 && raw.endsWith(close.repeat(extra))) raw = raw.slice(0, -extra);
      }
    }
    if (!/^https?:\/\/[^/\\\s]/i.test(raw) || /[\s\\]/.test(raw)) {
      invalid++;
      continue;
    }
    try {
      const url = new URL(raw);
      if (url.username || url.password) invalid++;
      else urls.add(url.href);
    } catch { invalid++; }
    if (urls.size > 50) throw new Error('limit');
  }
  if (!urls.size) throw new Error(input.length || !selection ? 'unsupported' : 'empty');
  return { urls: [...urls], invalid };
}
