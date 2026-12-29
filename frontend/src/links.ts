// safeHref: nur https-Links werden als Verweis gesetzt. Andere Schemata
// (etwa javascript:) ergeben keinen Link.
export function safeHref(url: string | null | undefined): string | undefined {
  if (!url) return undefined
  try {
    const u = new URL(url)
    return u.protocol === 'https:' ? u.href : undefined
  } catch {
    return undefined
  }
}
