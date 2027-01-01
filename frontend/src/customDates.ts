// Reine Datumswerte (JJJJ-MM-TT) ohne Zeitzone, für eigene Felder und Filter.

// Datum des Geräts als JJJJ-MM-TT (nie toISOString, das rechnet in UTC).
export function todayISO(d: Date = new Date()): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

// JJJJ-MM-TT als lokales Datum (Mitternacht), für die Anzeige.
export function parseISODate(s: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s)
  if (!m) return null
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
  return d.getMonth() === Number(m[2]) - 1 ? d : null
}

// monthsBeforeISO: gleicher Tag n Monate früher, am Monatsende begrenzt
// (31. August minus 6 Monate = 28. bzw. 29. Februar). Rein rechnerisch,
// ohne Date-Objekt, damit keine Zeitzone hineinspielt.
export function monthsBeforeISO(today: string, n: number): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(today)
  if (!m) return today
  let y = Number(m[1])
  let mo = Number(m[2]) - Math.max(0, Math.floor(n))
  while (mo < 1) {
    mo += 12
    y--
  }
  const leap = (y % 4 === 0 && y % 100 !== 0) || y % 400 === 0
  const last = [31, leap ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31][mo - 1]
  const d = Math.min(Number(m[3]), last)
  const p = (x: number) => String(x).padStart(2, '0')
  return `${String(y).padStart(4, '0')}-${p(mo)}-${p(d)}`
}
