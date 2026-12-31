// Checks web/static/format.js against the cases shared with the Go side
// (internal/core/testdata/format_cases.json). Run: node scripts/format_test.mjs
import { readFileSync } from 'node:fs';

const root = new URL('..', import.meta.url);
const src = readFileSync(new URL('web/static/format.js', root), 'utf8');
const fmt = await import('data:text/javascript,' + encodeURIComponent(src));
const cases = JSON.parse(readFileSync(new URL('internal/core/testdata/format_cases.json', root), 'utf8'));

let failed = 0;
for (const c of cases) {
  const html = fmt.toHTML(c.in);
  const plain = fmt.plain(c.in);
  if (html !== c.html) { failed++; console.error(`html  ${JSON.stringify(c.in)}\n  got  ${JSON.stringify(html)}\n  want ${JSON.stringify(c.html)}`); }
  if (plain !== c.plain) { failed++; console.error(`plain ${JSON.stringify(c.in)}\n  got  ${JSON.stringify(plain)}\n  want ${JSON.stringify(c.plain)}`); }
}

// Long messages full of stray markers must stay fast.
const long = '*a _b ==c '.repeat(3276);
const t0 = Date.now();
fmt.parse(long);
const ms = Date.now() - t0;
if (ms > 1000) { failed++; console.error(`parsing ${long.length} characters took ${ms} ms`); }

if (failed) {
  console.error(`FAIL: ${failed} problem(s)`);
  process.exit(1);
}
console.log(`ok: ${cases.length} formatting cases, ${long.length}-character stress text in ${ms} ms`);
