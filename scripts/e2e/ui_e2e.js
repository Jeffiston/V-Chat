// End-to-end UI test: three users (Alice, Bob, Carol) in separate browser
// contexts, each talking to its own vchat process. Started by run.sh.
const { chromium } = require('playwright');
const fs = require('fs');
const path = require('path');
const zlib = require('zlib');

const SP = process.env.E2E_DIR;
const shots = path.join(SP, 'shots');
fs.mkdirSync(shots, { recursive: true });
const token = (n) => JSON.parse(fs.readFileSync(path.join(SP, n, 'config.json'))).uiToken;

// Test assets: a generated PNG photo and a dummy PDF.
function writePNG(file, w, h) {
  const raw = Buffer.alloc((w * 3 + 1) * h);
  for (let y = 0; y < h; y++) {
    raw[y * (w * 3 + 1)] = 0;
    for (let x = 0; x < w; x++) {
      const o = y * (w * 3 + 1) + 1 + x * 3;
      raw[o] = 40 + (180 * x) / w; raw[o + 1] = 120 + (100 * y) / h; raw[o + 2] = 220 - (120 * x) / w;
    }
  }
  const crcTable = Array.from({ length: 256 }, (_, n) => { let c = n; for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1; return c >>> 0; });
  const crc = (buf) => { let c = 0xffffffff; for (const b of buf) c = crcTable[(c ^ b) & 0xff] ^ (c >>> 8); return (c ^ 0xffffffff) >>> 0; };
  const chunk = (type, data) => {
    const len = Buffer.alloc(4); len.writeUInt32BE(data.length);
    const td = Buffer.concat([Buffer.from(type), data]);
    const c = Buffer.alloc(4); c.writeUInt32BE(crc(td));
    return Buffer.concat([len, td, c]);
  };
  const ihdr = Buffer.alloc(13); ihdr.writeUInt32BE(w, 0); ihdr.writeUInt32BE(h, 4); ihdr[8] = 8; ihdr[9] = 2;
  fs.writeFileSync(file, Buffer.concat([Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', ihdr), chunk('IDAT', zlib.deflateSync(raw)), chunk('IEND', Buffer.alloc(0))]));
}
writePNG(path.join(SP, 'landscape.png'), 640, 420);
fs.writeFileSync(path.join(SP, 'Q4-report.pdf'), Buffer.concat([Buffer.from('%PDF-1.4\n'), Buffer.alloc(180000, 120)]));
const users = { Alice: 48801, Bob: 48802, Carol: 48803 };
const errors = [];

async function open(browser, name, opts = {}) {
  const ctx = await browser.newContext({ viewport: { width: 1180, height: 760 }, deviceScaleFactor: 1, ...opts });
  const page = await ctx.newPage();
  page.on('pageerror', (e) => errors.push(`${name}: pageerror ${e.message}`));
  page.on('console', (m) => { if (m.type() === 'error') errors.push(`${name}: console ${m.text()}`); });
  await page.goto(`http://127.0.0.1:${users[name]}/auth?t=${token(name)}`);
  await page.waitForSelector('.conv');
  return page;
}

const conv = (page, title) => page.locator('.conv', { has: page.locator('.conv-title', { hasText: new RegExp(`^${title}$`) }) });

(async () => {
  const browser = await chromium.launch();
  const alice = await open(browser, 'Alice');
  const bob = await open(browser, 'Bob');
  const carol = await open(browser, 'Carol');

  // Unauthenticated access is locked.
  const anon = await (await browser.newContext()).newPage();
  await anon.goto(`http://127.0.0.1:${users.Alice}/`);
  await anon.waitForSelector('#locked:not(.hidden)');
  const r = await anon.request.get(`http://127.0.0.1:${users.Alice}/api/conversations`);
  console.log('anon API status:', r.status());

  // Alice -> Bob direct message.
  await conv(alice, 'Bob').click();
  await alice.fill('#input', 'Hi Bob! 👋 Lunch at 12?');
  await alice.press('#input', 'Enter');
  await alice.waitForSelector('.msg.out .tick.delivered', { timeout: 10000 });
  console.log('alice: message delivered (✓✓)');

  // Bob sees unread badge, opens chat, replies.
  await bob.waitForSelector('.conv .badge');
  console.log('bob: unread badge =', await bob.locator('.conv .badge').first().textContent(), '| title =', await bob.title());
  await bob.screenshot({ path: path.join(shots, '1-bob-unread.png') });
  await conv(bob, 'Alice').click();
  await bob.waitForSelector('.msg.in .text');
  await bob.fill('#input', 'Sure, see you there.\nI will book a table for 3 🍕');
  await bob.press('#input', 'Enter');
  await alice.waitForSelector('.msg.in .text >> text=book a table');
  console.log('alice: got reply');

  // Alice creates a group with Bob and Carol.
  await alice.click('#new-group');
  await alice.fill('#group-name', 'Project Phoenix');
  await alice.locator('#group-people label', { hasText: 'Bob' }).locator('input').check();
  await alice.locator('#group-people label', { hasText: 'Carol' }).locator('input').check();
  await alice.screenshot({ path: path.join(shots, '2-alice-new-group.png') });
  await alice.click('#group-create');
  await alice.waitForSelector('#chat-name >> text=Project Phoenix');
  await alice.fill('#input', 'Kick-off tomorrow at 10:00. Agenda: https://intranet.local/phoenix');
  await alice.press('#input', 'Enter');
  await alice.setInputFiles('#file-input', path.join(SP, 'landscape.png'));
  await alice.waitForSelector('.msg.out img.media');
  await alice.setInputFiles('#file-input', path.join(SP, 'Q4-report.pdf'));
  await alice.waitForSelector('.msg.out a.file');
  console.log('alice: group created, photo + file sent');

  // Carol receives the group, photo and file; replies.
  await conv(carol, 'Project Phoenix').waitFor();
  await conv(carol, 'Project Phoenix').click();
  await carol.waitForSelector('.msg.in img.media');
  await carol.waitForSelector('.msg.in a.file >> text=Q4-report.pdf');
  const imgOk = await carol.locator('.msg.in img.media').evaluate((img) => img.complete && img.naturalWidth > 0);
  console.log('carol: photo rendered =', imgOk);
  await carol.fill('#input', 'Looks great! I will bring the mock-ups.');
  await carol.press('#input', 'Enter');
  await bob.waitForSelector('.conv-title >> text=Project Phoenix');
  await conv(bob, 'Project Phoenix').click();
  await bob.waitForSelector('.msg.in .text >> text=mock-ups');
  await alice.waitForSelector('.msg.in .text >> text=mock-ups');
  await alice.waitForTimeout(500);
  await alice.screenshot({ path: path.join(shots, '3-alice-group.png') });
  await carol.screenshot({ path: path.join(shots, '4-carol-group.png') });

  // Downloaded file is served as an attachment, sandboxed.
  const href = await carol.locator('.msg.in a.file').getAttribute('href');
  const fr = await carol.request.get(`http://127.0.0.1:${users.Carol}${href}`);
  console.log('file download:', fr.status(), fr.headers()['content-disposition'], '| csp:', fr.headers()['content-security-policy']);

  // Group info dialog + admin removes Carol.
  await alice.click('#chat-info');
  await alice.waitForSelector('#dlg-info[open]');
  await alice.screenshot({ path: path.join(shots, '5-alice-group-info.png') });
  await alice.locator('#info-members .person', { hasText: 'Carol' }).locator('button').click();
  await carol.waitForSelector('.sys >> text=Alice removed you');
  await carol.waitForSelector('#composer-notice:not(.hidden)');
  console.log('carol: removed, composer disabled');
  await alice.locator('#dlg-info [data-close]').click();

  // Lightbox.
  await bob.locator('.msg.in img.media').click();
  await bob.waitForSelector('#lightbox:not(.hidden)');
  await bob.screenshot({ path: path.join(shots, '6-bob-lightbox.png') });
  await bob.keyboard.press('Escape');

  // Dark mode + narrow (phone-width) layout.
  const dark = await open(browser, 'Bob', { colorScheme: 'dark' });
  await conv(dark, 'Project Phoenix').click();
  await dark.waitForSelector('.msg img.media');
  await dark.waitForTimeout(400);
  await dark.screenshot({ path: path.join(shots, '7-bob-dark.png') });
  const phone = await open(browser, 'Alice', { viewport: { width: 390, height: 760 } });
  await phone.screenshot({ path: path.join(shots, '8-alice-phone-list.png') });
  await conv(phone, 'Bob').click();
  await phone.waitForSelector('.msg');
  await phone.screenshot({ path: path.join(shots, '9-alice-phone-chat.png') });

  // Settings: rename Bob -> name propagates to Alice via discovery.
  await bob.click('#me-btn');
  await bob.fill('#set-name', 'Bob Builder');
  await bob.click('#settings-form button[type=submit]');
  await alice.waitForSelector('.conv-title >> text=Bob Builder', { timeout: 10000 });
  console.log('alice: sees renamed Bob');

  console.log('JS errors:', errors.length ? errors : 'none');
  await browser.close();
})().catch((e) => { console.error('FAILED:', e); console.log('JS errors:', errors); process.exit(1); });
