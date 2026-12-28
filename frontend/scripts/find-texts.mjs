// Sucht fest eingebaute, sichtbare Texte im Frontend (außerhalb von src/i18n):
//   - Text in JSX
//   - placeholder, title, aria-label, alt, label (Attribute und Objekt-Eigenschaften)
//   - Toasts, Fehlermeldungen und Dialoge (notify, setError, confirm, alert, prompt, new Error …)
//   - Zeichenketten als JSX-Inhalt, auch in Bedingungen ({x ? 'Ja' : 'Nein'})
// Bestehende Funde stehen in ../.ci/texte-baseline.txt; nur neue lassen die Prüfung
// scheitern. Ausgabe: "datei: art: text", sortiert.
//
//   node scripts/find-texts.mjs            prüfen (Code 1 bei neuen Funden)
//   node scripts/find-texts.mjs --list     alle Funde ausgeben
//   node scripts/find-texts.mjs --list --lines   mit Zeilennummern (zum Arbeiten)
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'

const here = path.dirname(fileURLToPath(import.meta.url))
const root = path.resolve(here, '..')
const baselinePath = path.resolve(root, '../.ci/texte-baseline.txt')
const args = new Set(process.argv.slice(2))

// Ganze Dateien, die nicht übersetzt werden, weil die Funktion ausgeblendet ist
// (CLAUDE.md, Phase 2c und 6). Jede mit Begründung.
const SKIP_FILES = {
  'src/components/VaultQuizModal.tsx': 'Quiz ausgeblendet',
  'src/components/PublicCollectionView.tsx': 'öffentliche Seiten ausgeblendet',
  'src/components/PublicForSaleView.tsx': 'öffentliche Seiten und Verkauf ausgeblendet',
  'src/components/DiscogsListingModal.tsx': 'Verkauf ausgeblendet',
}

// Sprachneutral, in beiden Sprachen gleich: Formate und Einheiten, Währungen,
// Marken und Beispielwerte (Katalognummern, Labelnamen). Keine Übersetzung nötig.
const NEUTRAL = new Set([
  'LP', 'EP', 'CD', 'Album', 'Mini-Album', 'Barcode', 'all',
  '12&quot;', '10&quot;', '7&quot;', '7&quot; / 45s', '45 RPM', '78 RPM', '33 ⅓ RPM', '33⅓ RPM', '33⅓ & 45 RPM',
  'GBP (£)', 'USD ($)', 'EUR (€)',
  'Discogs', 'Spotify', 'YouTube', 'YouTube Music', 'Bandcamp', 'Apple Music',
  'Harvest', 'SHVL 804', 'SHVL 804 A-2',
])

const TEXT_ATTRS = new Set(['placeholder', 'title', 'aria-label', 'alt', 'label', 'heading', 'aria-description', 'aria-placeholder'])
const TEXT_PROPS = new Set(['placeholder', 'title', 'label', 'description', 'hint', 'message', 'text', 'ariaLabel', 'confirmLabel', 'emptyText'])
const TEXT_CALLS = new Set(['notify', 'setError', 'setMessage', 'setNotice', 'setInfo', 'setWarning', 'setStatusText', 'alert', 'confirm', 'prompt', 'toast', 'showToast', 'setToast', 'Error'])
const LETTER = /[A-Za-zÄÖÜäöüß]{2,}/

function walk(dir, out = []) {
  for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, e.name)
    if (e.isDirectory()) {
      if (e.name !== 'i18n') walk(p, out)
    } else if (/\.(tsx?|jsx?)$/.test(e.name) && !e.name.endsWith('.d.ts')) out.push(p)
  }
  return out
}

function literalText(n) {
  if (ts.isStringLiteral(n) || ts.isNoSubstitutionTemplateLiteral(n)) return n.text
  if (ts.isTemplateExpression(n)) return n.head.text + n.templateSpans.map((s) => '${…}' + s.literal.text).join('')
  return null
}

// Zeichenketten in Ausdrücken, die direkt angezeigt werden (Bedingungen, ??, ||, &&)
function displayedLiterals(n, out) {
  if (!n) return out
  const lt = literalText(n)
  if (lt !== null) { out.push([n, lt]); return out }
  if (ts.isParenthesizedExpression(n)) return displayedLiterals(n.expression, out)
  if (ts.isConditionalExpression(n)) { displayedLiterals(n.whenTrue, out); displayedLiterals(n.whenFalse, out); return out }
  if (ts.isBinaryExpression(n) && [ts.SyntaxKind.AmpersandAmpersandToken, ts.SyntaxKind.BarBarToken, ts.SyntaxKind.QuestionQuestionToken, ts.SyntaxKind.PlusToken].includes(n.operatorToken.kind)) {
    displayedLiterals(n.left, out); displayedLiterals(n.right, out); return out
  }
  return out
}

function calleeName(e) {
  if (ts.isIdentifier(e)) return e.text
  if (ts.isPropertyAccessExpression(e)) return e.name.text
  return ''
}

const findings = []
for (const file of walk(path.join(root, 'src'))) {
  const rel = path.relative(root, file).split(path.sep).join('/')
  if (SKIP_FILES[rel]) continue
  const src = ts.createSourceFile(file, fs.readFileSync(file, 'utf8'), ts.ScriptTarget.Latest, true, file.endsWith('x') ? ts.ScriptKind.TSX : ts.ScriptKind.TS)
  const add = (node, kind, text) => {
    const clean = text.replace(/\s+/g, ' ').trim()
    if (!LETTER.test(clean) || NEUTRAL.has(clean)) return
    const line = src.getLineAndCharacterOfPosition(node.getStart(src)).line + 1
    findings.push({ rel, line, kind, text: clean })
  }
  const visit = (n) => {
    if (ts.isJsxText(n)) add(n, 'jsx', n.text)
    else if (ts.isJsxAttribute(n)) {
      const name = n.name.getText(src)
      if (TEXT_ATTRS.has(name) && n.initializer) {
        if (ts.isStringLiteral(n.initializer)) add(n, name, n.initializer.text)
        else if (ts.isJsxExpression(n.initializer)) for (const [m, s] of displayedLiterals(n.initializer.expression, [])) add(m, name, s)
      }
    } else if (ts.isJsxExpression(n) && n.parent && (ts.isJsxElement(n.parent) || ts.isJsxFragment(n.parent))) {
      for (const [m, s] of displayedLiterals(n.expression, [])) add(m, 'jsx-ausdruck', s)
    } else if (ts.isPropertyAssignment(n) && TEXT_PROPS.has(n.name.getText(src).replace(/['"]/g, ''))) {
      for (const [m, s] of displayedLiterals(n.initializer, [])) add(m, 'eigenschaft ' + n.name.getText(src), s)
    } else if ((ts.isCallExpression(n) || ts.isNewExpression(n)) && TEXT_CALLS.has(calleeName(n.expression))) {
      for (const a of n.arguments ?? []) for (const [m, s] of displayedLiterals(a, [])) add(m, calleeName(n.expression) + '()', s)
    }
    ts.forEachChild(n, visit)
  }
  visit(src)
}

findings.sort((a, b) => a.rel.localeCompare(b.rel) || a.line - b.line)
const key = (f) => `${f.rel}: ${f.kind}: ${f.text}`

if (args.has('--list')) {
  for (const f of findings) console.log(args.has('--lines') ? `${f.rel}:${f.line}: ${f.kind}: ${f.text}` : key(f))
  console.error(`${findings.length} Funde`)
  process.exit(0)
}
if (args.has('--write-baseline')) {
  const header = [
    '# Bestehende Funde von scripts/find-texts.mjs (frontend). Nur neue Funde lassen die Prüfung scheitern.',
    '# Übrig sind Texte ausgeblendeter Funktionen (src/features.ts): Nachfrage-Stufen, Verkauf, öffentliche',
    '# Seiten, Gewinn und Verlust, alter Discogs-Import und Push. Sie werden nicht übersetzt (CLAUDE.md, Phase 2c).',
  ]
  fs.writeFileSync(baselinePath, [...header, ...[...new Set(findings.map(key))].sort()].join('\n') + '\n')
  process.exit(0)
}

const baseline = new Set(fs.existsSync(baselinePath) ? fs.readFileSync(baselinePath, 'utf8').split('\n').filter((l) => l && !l.startsWith('#')) : [])
const now = new Set(findings.map(key))
const fresh = findings.filter((f) => !baseline.has(key(f)))
const gone = [...baseline].filter((k) => !now.has(k)).length
console.log(`Fest eingebaute Texte: ${now.size} bekannt in .ci/texte-baseline.txt (${gone} davon behoben), ${fresh.length} neu`)
for (const f of fresh) console.log(`  ${f.rel}:${f.line}: ${f.kind}: ${f.text}`)
process.exit(fresh.length ? 1 : 0)
