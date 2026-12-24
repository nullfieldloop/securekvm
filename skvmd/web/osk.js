'use strict';
// On-screen keyboard. It sends key positions like a real keyboard, on the
// same channel (input.js); the labels are those of the saved layout, from the
// device. Upright phones get a compact keyboard in three pages, wider screens
// a full one. Ctrl, Shift, Alt, AltGr and Windows: a tap holds the key for the
// next key or click, two quick taps lock it, and a tap lets it go.
(() => {
  const SHIFT = 0xe1, ALTGR = 0xe6;
  const MODS = { 0xe0: 'Ctrl', 0xe1: 'Shift', 0xe2: 'Alt', 0xe3: 'Win', 0xe4: 'Ctrl', 0xe6: 'AltGr' };
  const NAMES = {
    0x28: 'Enter', 0x29: 'Esc', 0x2a: '⌫', 0x2b: 'Tab', 0x2c: 'Space', 0x39: 'Caps',
    0x46: 'PrtSc', 0x47: 'ScrLk', 0x48: 'Pause', 0x49: 'Ins', 0x4a: 'Home', 0x4b: 'PgUp', 0x4c: 'Del', 0x4d: 'End', 0x4e: 'PgDn',
    0x4f: '→', 0x50: '←', 0x51: '↓', 0x52: '↑', 0x65: 'Menu',
  };
  const SPOKEN = { 0x2a: 'Backspace', 0x4f: 'Right', 0x50: 'Left', 0x51: 'Down', 0x52: 'Up', 0xe3: 'Windows' };
  for (let i = 1; i <= 12; i++) NAMES[0x39 + i] = `F${i}`;
  const WIDE_PX = 700; // from here the full keyboard fits
  const LOCK_MS = 400;

  // Rows: a number is a key (its HID usage), 'x' text is a character of the
  // layout, [key, width] a wider key, '@' starts a command.
  const letters = (s) => [...s].map((c) => 0x04 + c.charCodeAt(0) - 97);
  const range = (a, n) => Array.from({ length: n }, (_, i) => a + i);
  const DIGITS = range(0x1e, 10);
  const TOOLS = [0x29, 0x2b, 0xe0, 0xe2, 0xe3, 0x50, 0x52, 0x51, 0x4f, '@hide'];
  const SYMBOLS = '!"£$%^&*()-_=+[]{}#~@\'/?\\|<>:;`¬€';

  function compactRows(page) {
    if (page === 'symbols') {
      const all = [...SYMBOLS].filter((c) => strokeFor(c));
      const n = Math.ceil(all.length / 3);
      return [TOOLS, DIGITS, all.slice(0, n), all.slice(n, 2 * n), all.slice(2 * n),
        [['@letters', 1.5], ['@functions', 1.2], ',', [0x2c, 3], '.', [0x2a, 1.5], [0x28, 1.8]]];
    }
    if (page === 'functions') {
      return [TOOLS, range(0x3a, 6), range(0x40, 6), [0x49, 0x4a, 0x4b, 0x46, 0x47, 0x48], [0x4c, 0x4d, 0x4e, 0x65, 0x39, ALTGR],
        [['@letters', 1.5], ['@symbols', 1.5], [0x2c, 3], [0x2a, 1.5], [0x28, 1.8]]];
    }
    return [TOOLS, DIGITS, letters('qwertyuiop'), ['', ...letters('asdfghjkl'), ''],
      [[SHIFT, 1.5], ...letters('zxcvbnm'), [0x2a, 1.5]],
      [['@symbols', 1.5], ['@functions', 1.2], ',', [0x2c, 4], '.', [0x28, 1.8]]];
  }

  function fullRows() {
    const uk = !!keys[0x64]; // a key next to the left Shift, and one next to Enter
    return [
      [0x29, ...range(0x3a, 12), 0x46, 0x49, 0x4c],
      [0x35, ...DIGITS, 0x2d, 0x2e, [0x2a, 2], 0x4a],
      [[0x2b, 1.5], ...letters('qwertyuiop'), 0x2f, 0x30, uk ? ['', 1.5] : [0x31, 1.5], 0x4b],
      [[0x39, 1.75], ...letters('asdfghjkl'), 0x33, 0x34, ...(uk ? [0x32, [0x28, 1.25]] : [[0x28, 2.25]]), 0x4e],
      [[SHIFT, uk ? 1.25 : 2.25], ...(uk ? [0x64] : []), ...letters('zxcvbnm'), 0x36, 0x37, 0x38, [SHIFT, 1.75], 0x52, 0x4d],
      [[0xe0, 1.25], [0xe3, 1.25], [0xe2, 1.25], [0x2c, 5], [ALTGR, 1.25], [0x65, 1.25], [0xe4, 1.25], '@hide', 0x50, 0x51, 0x4f],
    ];
  }

  const COMMANDS = { letters: ['abc', 'Letters'], symbols: ['#+=', 'Symbols'], functions: ['Fn', 'Function keys'], hide: ['▾', 'Hide the keyboard'] };

  const box = $('osk');
  let keys = {}; // usage -> what it types: [plain, Shift, AltGr]
  let page = 'letters';
  let shape = ''; // what is drawn
  const mods = new Map(); // held modifier -> { locked, time }
  const held = new Map(); // pointer -> { btn, usage, extra } of a key held down

  // The key and modifier for a character, or null if the layout has none.
  function strokeFor(c) {
    for (const [usage, chars] of Object.entries(keys)) {
      const i = chars.indexOf(c);
      if (i >= 0) return { usage: Number(usage), extra: [0, SHIFT, ALTGR][i] };
    }
    return null;
  }

  // ---- drawing ----

  function draw() {
    if (box.hidden) return;
    const wide = box.clientWidth >= WIDE_PX;
    const next = wide ? 'full' : page;
    if (next === shape) return;
    shape = next;
    box.classList.toggle('full', wide);
    box.replaceChildren(...(wide ? fullRows() : compactRows(page)).map((row) => {
      const div = document.createElement('div');
      div.className = 'osk-row';
      div.append(...row.map(keyButton));
      return div;
    }));
    paint();
  }

  function keyButton(k) {
    let [what, width] = Array.isArray(k) ? k : [k, 1];
    if (what === '') {
      const gap = document.createElement('span');
      gap.style.flexGrow = width === 1 ? 0.5 : width;
      return gap;
    }
    const b = document.createElement('button');
    b.type = 'button';
    b.tabIndex = -1;
    b.style.flexGrow = width;
    if (typeof what === 'string' && what[0] === '@' && what.length > 1) {
      const [text, spoken] = COMMANDS[what.slice(1)];
      b.dataset.cmd = what.slice(1);
      b.className = 'osk-side';
      b.textContent = text;
      b.setAttribute('aria-label', spoken);
      return b;
    }
    if (typeof what === 'string') {
      const s = strokeFor(what);
      b.dataset.usage = s?.usage ?? '';
      b.dataset.extra = s?.extra || '';
      b.dataset.char = what;
      b.textContent = what;
      return b;
    }
    b.dataset.usage = what;
    const name = MODS[what] || NAMES[what];
    if (name) {
      b.textContent = name;
      b.className = what === 0x2c ? '' : 'osk-side';
      if (SPOKEN[what]) b.setAttribute('aria-label', SPOKEN[what]);
      if (MODS[what]) b.dataset.mod = what;
    }
    return b;
  }

  // Labels follow Shift and AltGr; held modifiers are marked.
  function paint() {
    const level = mods.has(ALTGR) ? 2 : mods.has(SHIFT) ? 1 : 0;
    for (const b of box.querySelectorAll('button')) {
      const usage = Number(b.dataset.usage);
      if (b.dataset.mod) {
        const m = mods.get(usage);
        b.setAttribute('aria-pressed', String(!!m));
        b.classList.toggle('locked', !!m?.locked);
      } else if (keys[usage] && !b.dataset.char) {
        b.textContent = keys[usage][level] || keys[usage][0];
        const other = keys[usage][1];
        // Both characters of a key that isn't a letter, as on a real one.
        if (!level && other && other.toLowerCase() !== keys[usage][0]) b.dataset.shifted = other;
        else delete b.dataset.shifted;
      }
    }
  }

  // ---- keys ----

  function toggleMod(usage) {
    const m = mods.get(usage);
    if (!m) {
      mods.set(usage, { locked: false, time: Date.now() });
      input.sendKey(usage, true);
    } else if (!m.locked && Date.now() - m.time < LOCK_MS) {
      m.locked = true;
    } else {
      mods.delete(usage);
      input.sendKey(usage, false);
    }
    paint();
  }

  // After a key or a click: let go of the modifiers that aren't locked.
  function endOnce() {
    for (const [usage, m] of [...mods]) {
      if (m.locked) continue;
      mods.delete(usage);
      input.sendKey(usage, false);
    }
    paint();
  }

  function press(id, b) {
    if (b.dataset.cmd) {
      if (b.dataset.cmd === 'hide') toggle(false);
      else { page = b.dataset.cmd; draw(); }
      return;
    }
    if (!b.dataset.usage) return;
    const usage = Number(b.dataset.usage);
    if (b.dataset.mod) { toggleMod(usage); return; }
    if ([...held.values()].some((h) => h.usage === usage)) return;
    const need = Number(b.dataset.extra);
    const extra = need && !mods.has(need) ? need : 0;
    if (extra) input.sendKey(extra, true);
    input.sendKey(usage, true);
    b.classList.add('down');
    held.set(id, { b, usage, extra });
  }

  function release(id) {
    const h = held.get(id);
    if (!h) return;
    held.delete(id);
    h.b.classList.remove('down');
    input.sendKey(h.usage, false);
    if (h.extra) input.sendKey(h.extra, false);
    if (!held.size) endOnce();
  }

  box.addEventListener('pointerdown', (e) => {
    e.preventDefault(); // the remote screen keeps the focus
    const b = e.target.closest('button');
    if (!b || e.button) return;
    if (e.pointerType === 'mouse') b.setPointerCapture(e.pointerId);
    press(e.pointerId, b);
  });
  for (const t of ['pointerup', 'pointercancel']) window.addEventListener(t, (e) => release(e.pointerId));
  for (const t of ['mousedown', 'touchstart']) box.addEventListener(t, (e) => e.preventDefault(), { passive: false });
  box.addEventListener('contextmenu', (e) => e.preventDefault());
  // A screen reader clicks without a pointer.
  box.addEventListener('click', (e) => {
    const b = e.target.closest('button');
    if (b && e.detail === 0) { press('click', b); release('click'); }
  });

  // Everything was released (focus lost, page hidden, viewer closed).
  input.onRelease = () => {
    for (const h of held.values()) h.b.classList.remove('down');
    held.clear();
    mods.clear();
    paint();
  };
  input.onClick = endOnce;

  // ---- open and close ----

  function toggle(on) {
    if (!on) {
      for (const id of [...held.keys()]) release(id);
      for (const usage of [...mods.keys()]) { mods.delete(usage); input.sendKey(usage, false); }
    }
    box.hidden = !on;
    shape = '';
    draw();
    for (const id of ['osk-btn', 'full-osk']) $(id).setAttribute('aria-pressed', String(on));
    $('screen').focus({ preventScroll: true });
  }
  for (const id of ['osk-btn', 'full-osk']) $(id).addEventListener('click', () => toggle(box.hidden));
  new ResizeObserver(draw).observe($('viewer'));

  // The layouts of the device and the one saved (viewer.js).
  window.renderKeyboard = (layouts, saved) => {
    keys = layouts.find((l) => l.id === saved)?.keys || {};
    shape = '';
    draw();
  };
})();
