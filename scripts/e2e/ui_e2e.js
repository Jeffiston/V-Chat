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

// Records browser notifications instead of showing them.
const fakeNotifications = () => {
  window.__notes = [];
  window.Notification = class {
    static permission = 'granted';
    static requestPermission() { return Promise.resolve('granted'); }
    constructor(title, opts = {}) { Object.assign(this, { title, ...opts }); window.__notes.push(this); }
    click() { if (this.onclick) this.onclick(); }
    close() {}
  };
};

async function open(browser, name, opts = {}, init) {
  const ctx = await browser.newContext({ viewport: { width: 1180, height: 760 }, deviceScaleFactor: 1, ...opts });
  if (init) await ctx.addInitScript(init);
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
  const bob = await open(browser, 'Bob', {}, fakeNotifications);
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

  // Read receipts: Bob has the chat open and sees the message, so Alice's
  // double tick turns into a ○.
  await alice.waitForSelector('.msg.out .tick.read circle', { timeout: 10000 });
  console.log('alice: read mark ○ shown');

  // Typing indicator.
  await bob.type('#input', 'typing…', { delay: 30 });
  await alice.waitForSelector('#chat-sub.typing');
  console.log('alice: header shows', JSON.stringify(await alice.textContent('#chat-sub')));
  await bob.fill('#input', '');

  // Reply to Bob's message.
  const bobMsg = alice.locator('.msg.in', { hasText: 'book a table' });
  await bobMsg.hover();
  await bobMsg.locator('[data-act=reply]').click();
  await alice.waitForSelector('#compose-bar:not(.hidden)');
  await alice.fill('#input', 'Perfect, thanks!');
  await alice.press('#input', 'Enter');
  await bob.waitForSelector('.msg.in .quote >> text=book a table');
  console.log('bob: sees the reply with quote');

  // Bob reacts to Alice's message.
  const aliceMsg = bob.locator('.msg.in', { hasText: 'Lunch at 12' });
  await aliceMsg.hover();
  await aliceMsg.locator('[data-act=react]').click();
  await bob.locator('#react-picker button', { hasText: '👍' }).click();
  await alice.waitForSelector('.msg.out .chip >> text=👍');
  console.log('alice: sees 👍 reaction');

  // Editing: only while the message is unseen (and within an hour).
  const seenMsg = alice.locator('.msg.out', { hasText: 'Lunch at 12' });
  await seenMsg.hover();
  if (await seenMsg.locator('[data-act=edit]').count()) throw new Error('a seen message offers Edit');
  await seenMsg.click({ button: 'right' });
  if (await alice.locator('#ctx-menu .ctx-item', { hasText: 'Edit' }).count()) throw new Error('a seen message offers Edit in the menu');
  await alice.keyboard.press('Escape');
  console.log('alice: no Edit on a message Bob has already seen');
  await conv(bob, 'Carol').click(); // Bob looks at another chat
  await alice.fill('#input', 'Meeting at 3?');
  await alice.press('#input', 'Enter');
  const fresh = alice.locator('.msg.out', { hasText: 'Meeting at 3?' });
  await fresh.locator('.tick.delivered').waitFor();
  await fresh.hover();
  await fresh.locator('[data-act=edit]').click();
  await alice.fill('#input', 'Meeting at 3:30?');
  await alice.press('#input', 'Enter');
  await alice.waitForSelector('.msg.out .text >> text=Meeting at 3:30?');
  await conv(bob, 'Alice').click();
  await bob.waitForSelector('.msg.in .text >> text=Meeting at 3:30?');
  await bob.waitForSelector('.msg.in .edited');
  console.log('bob: sees the message Alice edited before he saw it');
  const edited = alice.locator('.msg.out', { hasText: 'Meeting at 3:30?' });
  await edited.locator('.tick.read').waitFor();
  await edited.hover();
  if (await edited.locator('[data-act=edit]').count()) throw new Error('Edit still offered after Bob saw it');
  console.log('alice: Edit disappeared once Bob saw it');

  // Delete for everyone.
  await alice.fill('#input', 'oops, wrong chat');
  await alice.press('#input', 'Enter');
  await bob.waitForSelector('.msg.in .text >> text=oops, wrong chat');
  alice.once('dialog', (d) => d.accept());
  const oops = alice.locator('.msg.out', { hasText: 'oops, wrong chat' });
  await oops.hover();
  await oops.locator('[data-act=delete]').click();
  await bob.waitForSelector('.msg.in .deleted');
  console.log('bob: sees "This message was deleted"');

  // Message info lists who read it.
  const thanks = alice.locator('.msg.out', { hasText: 'Perfect, thanks' });
  await thanks.locator('.tick.read').waitFor(); // Bob has seen it
  await thanks.hover();
  await thanks.locator('[data-act=info]').click();
  await alice.waitForSelector('#dlg-msginfo[open] .pname >> text=Bob');
  console.log('alice: message info shows Bob read it');
  await alice.locator('#dlg-msginfo [data-close]').click();
  await alice.mouse.move(5, 5);
  await alice.waitForTimeout(300);
  await alice.screenshot({ path: path.join(shots, '10-alice-dm-features.png') });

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

  // Browser notification with click-through: Bob is in the group chat when
  // Alice messages him directly.
  await conv(alice, 'Bob').click();
  await alice.fill('#input', 'ping from Alice');
  await alice.press('#input', 'Enter');
  await bob.waitForFunction(() => window.__notes.some((n) => n.body === 'ping from Alice'));
  const note = await bob.evaluate(() => { const n = window.__notes.find((x) => x.body === 'ping from Alice'); return { title: n.title, tag: n.tag, persistent: n.requireInteraction }; });
  console.log('bob: browser notification', JSON.stringify(note));
  if (!note.persistent) throw new Error('notification is not persistent (requireInteraction)');
  await bob.evaluate(() => window.__notes.find((x) => x.body === 'ping from Alice').click());
  await bob.waitForSelector('#chat-name >> text=Alice');
  console.log('bob: clicking the notification opened the chat with Alice');
  await alice.waitForFunction(() => {
    const m = [...document.querySelectorAll('.msg.out')].find((x) => x.textContent.includes('ping from Alice'));
    return m && m.querySelector('.tick.read');
  }, null, { timeout: 10000 });

  // Read only when seen: Bob is elsewhere while Alice sends a long burst.
  await conv(bob, 'Project Phoenix').click();
  const bobConvId = await conv(alice, 'Bob').getAttribute('data-id');
  await alice.evaluate(async (c) => {
    for (let i = 1; i <= 30; i++) {
      await fetch(`/api/conversations/${encodeURIComponent(c)}/messages`, {
        method: 'POST', headers: { 'X-VChat': '1', 'Content-Type': 'application/json' },
        body: JSON.stringify({ text: `Status update #${i}` }),
      });
    }
  }, bobConvId);
  await alice.waitForSelector('.msg.out >> text=Status update #30');
  await conv(bob, 'Alice').click();
  await bob.waitForSelector('.unread-divider >> text=30 unread messages');
  await bob.waitForTimeout(1500);
  // Match the message text exactly: "Status update #3" + "01:05 PM" contains "#30".
  const statusOf = (n) => alice.locator('.msg.out', { has: alice.locator('.text', { hasText: new RegExp(`^Status update #${n}$`) }) })
    .locator('.tick').getAttribute('class');
  const lastStatus = () => statusOf(30);
  const firstStatus = () => statusOf(1);
  console.log('alice: after Bob opened the chat: #1 =', await firstStatus(), '| #30 =', await lastStatus());
  if (!(await lastStatus()).includes('delivered')) throw new Error('unseen message reported as read');
  console.log('bob: jump button badge =', await bob.textContent('#to-bottom-count'));
  await bob.screenshot({ path: path.join(shots, '11-bob-unread-divider.png') });
  await bob.click('#to-bottom');
  await alice.waitForFunction(() => {
    const m = [...document.querySelectorAll('.msg.out')].find((x) => x.querySelector('.text')?.textContent === 'Status update #30');
    return m && m.querySelector('.tick.read');
  }, null, { timeout: 10000 });
  console.log('alice: #30 shows ○ after Bob scrolled down');

  // Pin to top.
  await conv(alice, 'Carol').hover();
  await conv(alice, 'Carol').locator('.pin-btn').click();
  await alice.waitForFunction(() => document.querySelector('#conv-list .conv .conv-title').textContent === 'Carol');
  console.log('alice: Carol pinned to the top:', await alice.locator('#conv-list .conv').first().locator('.pin').count() === 1);

  // Emoji picker inside the message box.
  await alice.click('#emoji-btn');
  await alice.waitForSelector('#emoji-picker:not(.hidden) .ep-grid button');
  const tabs = await alice.locator('#ep-tabs button').evaluateAll((bs) => bs.map((b) => b.title));
  const count = await alice.locator('#ep-body .ep-grid button').count();
  console.log(`alice: emoji picker: ${count} emoji, tabs = ${tabs.join(' | ')}`);
  await alice.screenshot({ path: path.join(shots, '15-alice-emoji-picker.png') });
  await alice.fill('#ep-search', 'rocket');
  await alice.locator('#ep-body [data-emoji]').first().click();
  await alice.fill('#ep-search', 'flag: Ukraine');
  const flag = await alice.locator('#ep-body [data-emoji]').count();
  console.log('alice: flag search results =', flag);
  if (!flag) throw new Error('flag search found nothing');
  await alice.fill('#ep-search', 'flag');
  await alice.screenshot({ path: path.join(shots, '16-alice-emoji-flags.png') });
  const firstResults = async (q) => {
    await alice.fill('#ep-search', q);
    return (await alice.locator('#ep-body [data-emoji]').evaluateAll((bs) => bs.slice(0, 12).map((b) => b.dataset.emoji))).join('');
  };
  const smile = await firstResults('smile');
  const kiss = await firstResults('kiss');
  console.log(`alice: search "smile" -> ${smile} | "kiss" -> ${kiss}`);
  if (!smile.includes('\u{1F600}') || !kiss.includes('\u{1F618}') || !kiss.includes('\u{1F48B}')) throw new Error('keyword search misses');
  await alice.fill('#ep-search', '');
  const groups = await alice.locator('#ep-body h5').count();
  console.log('alice: picker sub-groups =', groups);
  if (groups < 50) throw new Error('sub-groups missing');
  await alice.keyboard.press('Escape');
  const typed = await alice.inputValue('#input');
  if (typed !== '\u{1F680}') throw new Error(`inserted ${JSON.stringify(typed)}`);
  await alice.press('#input', 'Enter');
  await bob.waitForSelector('.msg.in .text.jumbo >> text=\u{1F680}');
  console.log('bob: sees the emoji-only message large');
  // Suggestions while typing: "kiss" offers emoji, Tab replaces the word.
  await alice.type('#input', 'Sending you a kiss', { delay: 15 });
  await alice.waitForSelector('#emoji-suggest:not(.hidden) button');
  const offered = (await alice.locator('#emoji-suggest button').evaluateAll((bs) => bs.map((b) => b.textContent))).join(' ');
  console.log('alice: typing "kiss" suggests', offered);
  await alice.screenshot({ path: path.join(shots, '17-alice-emoji-suggest.png') });
  await alice.keyboard.press('Tab');
  const replaced = await alice.inputValue('#input');
  if (replaced.includes('kiss') || !replaced.startsWith('Sending you a ')) throw new Error(`Tab gave ${JSON.stringify(replaced)}`);
  console.log('alice: Tab turned it into', JSON.stringify(replaced));
  await alice.press('#input', 'Enter');
  // React with any emoji through "+".
  const target = alice.locator('.msg.in', { hasText: 'book a table' });
  await target.hover();
  await target.locator('[data-act=react]').click();
  await alice.locator('#react-picker .more').click();
  await alice.waitForSelector('#emoji-picker:not(.hidden) .ep-grid button');
  await alice.fill('#ep-search', 'partying');
  await alice.locator('#ep-body [data-emoji]').first().click();
  await bob.waitForSelector('.msg.out .chip >> text=\u{1F973}');
  console.log('bob: sees the 🥳 reaction picked from the full emoji list');

  // Right-click menus: on a message...
  const bobLine = alice.locator('.msg.in', { hasText: 'book a table' });
  await bobLine.click({ button: 'right' });
  await alice.waitForSelector('#ctx-menu:not(.hidden)');
  console.log('alice: message menu =', (await alice.locator('#ctx-menu .ctx-item').allTextContents()).join(' | '));
  await alice.screenshot({ path: path.join(shots, '13-alice-message-menu.png') });
  await alice.locator('#ctx-menu .ctx-item', { hasText: 'Reply' }).click();
  await alice.waitForSelector('#compose-bar:not(.hidden) >> text=Replying to Bob');
  await alice.keyboard.press('Escape');
  await bobLine.click({ button: 'right' });
  await alice.locator('#ctx-menu .ctx-emojis button', { hasText: '😂' }).click();
  await bob.waitForSelector('.msg.out .chip >> text=😂');
  console.log('bob: sees 😂 added from the context menu');

  // ...and on a chat.
  await conv(alice, 'Carol').click({ button: 'right' });
  const del = alice.locator('#ctx-menu .ctx-item', { hasText: 'Delete chat' });
  console.log('alice: "Delete chat" for Carol disabled =', await del.isDisabled(), '|', await del.locator('small').textContent());
  await alice.screenshot({ path: path.join(shots, '14-alice-chat-menu.png') });
  await alice.locator('#ctx-menu .ctx-item', { hasText: 'Add to group' }).click();
  await alice.waitForSelector('#dlg-addto[open]');
  await alice.locator('#addto-list .person', { hasText: 'Project Phoenix' }).locator('button').click();
  await carol.waitForSelector('#composer:not(.hidden)');
  console.log('carol: re-added to "Project Phoenix" from the context menu');

  // Forward: Bob forwards Alice's group photo to Carol from the hover bar...
  await conv(bob, 'Project Phoenix').click();
  const photo = bob.locator('.msg.in', { has: bob.locator('img.media') }).first();
  await photo.hover();
  await photo.locator('[data-act="forward"]').click();
  await bob.waitForSelector('#dlg-forward[open]');
  const thumb = await bob.locator('#forward-preview img').count();
  await bob.fill('#forward-filter', 'car');
  const matches = await bob.locator('#forward-list .pname').allTextContents();
  if (matches.join() !== 'Carol') throw new Error(`forward search "car" showed ${JSON.stringify(matches)}`);
  await bob.locator('#forward-list .person', { hasText: 'Carol' }).locator('input').check();
  await bob.screenshot({ path: path.join(shots, '15-bob-forward-dialog.png') });
  await bob.click('#forward-send');
  await bob.waitForSelector('.toast >> text=Forwarded to Carol');
  console.log(`bob: forward dialog (photo preview = ${thumb === 1}, search "car" -> ${matches}) forwarded the photo to Carol`);
  await conv(carol, 'Bob').click();
  const fwdPhoto = carol.locator('.msg.in', { has: carol.locator('.fwd-label') }).locator('img.media');
  await fwdPhoto.waitFor();
  const fwdOk = await fwdPhoto.evaluate((img) => img.decode().then(() => img.naturalWidth > 0, () => false));
  if (!fwdOk) throw new Error('the forwarded photo did not load at Carol');
  console.log('carol: sees "Forwarded" and the photo loads =', fwdOk);
  await carol.screenshot({ path: path.join(shots, '16-carol-forwarded.png') });
  // ...and Alice forwards Carol's group message to two chats from the right-click menu.
  await conv(alice, 'Project Phoenix').click();
  await alice.locator('.msg.in', { hasText: 'mock-ups' }).click({ button: 'right' });
  await alice.locator('#ctx-menu .ctx-item', { hasText: 'Forward' }).click();
  await alice.waitForSelector('#dlg-forward[open]');
  await alice.locator('#forward-list .person', { hasText: 'Bob' }).locator('input').check();
  await alice.locator('#forward-list .person', { hasText: 'Carol' }).locator('input').check();
  const label = await alice.textContent('#forward-send');
  await alice.click('#forward-send');
  await alice.waitForSelector('.toast >> text=Forwarded to 2 chats');
  await conv(bob, 'Alice').click();
  await bob.locator('.msg.in', { has: bob.locator('.fwd-label') }).locator('.text', { hasText: 'mock-ups' }).waitFor();
  await conv(carol, 'Alice').click();
  await carol.locator('.msg.in', { has: carol.locator('.fwd-label') }).locator('.text', { hasText: 'mock-ups' }).waitFor();
  console.log(`alice: "${label}" from the message menu; Bob and Carol see the forwarded text`);

  // Formatting: *bold*, _italic_ and ==highlight==, typed by hand...
  await conv(alice, 'Bob').click();
  await alice.fill('#input', 'Please *read* _this_ ==today==');
  await alice.press('#input', 'Enter');
  const fmtMsg = bob.locator('.msg.in .text', { hasText: 'Please read this today' }).last();
  await fmtMsg.waitFor();
  const parts = await fmtMsg.evaluate((el) => [...el.querySelectorAll('strong, em, mark')].map((n) => `${n.localName}:${n.textContent}`).join(' '));
  if (parts !== 'strong:read em:this mark:today') throw new Error(`formatted parts at Bob: ${parts}`);
  // The chat list refreshes a moment after a message arrives.
  await conv(bob, 'Alice').locator('.conv-preview', { hasText: /^Please read this today$/ }).waitFor({ timeout: 10000 });
  const listPreview = await conv(bob, 'Alice').locator('.conv-preview').textContent();
  console.log(`bob: sees ${parts}; chat list preview without markers = ${JSON.stringify(listPreview)}`);
  // ...and from the shortcuts and the bar that appears over selected text.
  await alice.fill('#input', 'Deadline moved to Friday');
  await alice.locator('#input').selectText();
  await alice.waitForSelector('#format-bar:not(.hidden)');
  await alice.keyboard.press('Control+b');
  const bolded = await alice.inputValue('#input');
  await alice.keyboard.press('Control+b');
  const unbolded = await alice.inputValue('#input');
  await alice.keyboard.press('Control+b');
  await alice.evaluate(() => document.querySelectorAll('.toast').forEach((t) => t.remove())); // earlier notices
  await alice.screenshot({ path: path.join(shots, '17-alice-format-bar.png'), clip: { x: 360, y: 560, width: 820, height: 200 } });
  await alice.locator('#format-bar [data-format="=="]').click();
  const both = await alice.inputValue('#input');
  if (bolded !== '*Deadline moved to Friday*' || unbolded !== 'Deadline moved to Friday' || both !== '==*Deadline moved to Friday*==') {
    throw new Error(`format shortcuts: ${JSON.stringify([bolded, unbolded, both])}`);
  }
  await alice.press('#input', 'Enter');
  const hl = bob.locator('.msg.in .text mark', { hasText: 'Deadline moved to Friday' });
  await hl.waitFor();
  if ((await hl.locator('strong').count()) !== 1) throw new Error('highlighted text is not bold at Bob');
  await bob.screenshot({ path: path.join(shots, '18-bob-formatted.png') });
  console.log(`alice: Ctrl+B -> ${bolded}, again -> ${unbolded}, then the bar's highlight -> ${both}; Bob sees it bold and highlighted`);

  // Settings: gear button, sounds, persistent pop-ups, about.
  await alice.click('#settings-btn');
  await alice.waitForSelector('#dlg-settings[open]');
  const sounds = await alice.locator('#set-sound option').allTextContents();
  console.log('alice: sounds =', sounds.join(', '), '| persistent default =', await alice.isChecked('#set-persistent'));
  await alice.selectOption('#set-sound', 'short3');
  await alice.waitForTimeout(300);
  await alice.screenshot({ path: path.join(shots, '12-alice-settings.png') });
  await alice.click('#settings-form button[type=submit]');
  const me = await alice.evaluate(() => fetch('/api/me').then((r) => r.json()));
  if (me.sound !== 'short3') throw new Error('sound not saved');
  console.log('alice: about text =', JSON.stringify(await alice.locator('.about-app p').nth(1).textContent()));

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

  // One window only: the title carries the marker the agent looks for...
  const title = await alice.title();
  if (!title.endsWith('V-Chat\u2060')) throw new Error(`title without marker: ${JSON.stringify(title)}`);
  // ...a "show" request switches the open window instead of opening another...
  const groupId = await conv(bob, 'Project Phoenix').getAttribute('data-id');
  await bob.evaluate((c) => fetch('/api/show', { method: 'POST', headers: { 'X-VChat': '1', 'Content-Type': 'application/json' },
    body: JSON.stringify({ conv: c }) }), groupId);
  await bob.waitForSelector('#chat-name >> text=Project Phoenix');
  console.log('bob: "show" request switched the open window to the group');
  // ...and starting V-Chat again asks the running copy to show its window.
  const { execFileSync } = require('child_process');
  const out = execFileSync(path.join(SP, 'vchat'), ['--data', path.join(SP, 'Bob'), '--no-tray'], { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
  const second = fs.readFileSync(path.join(SP, 'Bob', 'vchat.log'), 'utf8').trim().split('\n').pop();
  console.log('second start:', second.replace(/^\S+ \S+ /, ''));
  if (!second.includes('asked it to show its window')) throw new Error('second start did not reuse the window');

  console.log('JS errors:', errors.length ? errors : 'none');
  await browser.close();
})().catch((e) => { console.error('FAILED:', e); console.log('JS errors:', errors); process.exit(1); });
