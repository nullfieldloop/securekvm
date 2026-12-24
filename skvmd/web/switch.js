'use strict';
// Port selector for the RM4PE's four-port switch: which computer the screen,
// keyboard and mouse belong to (POST /api/switch). /api/status carries the
// switch's state; pollStatus (app.js) calls renderSwitch with it, and on
// boards without a switch the selector stays hidden. Uses $ and api() from
// app.js.
let switchBusy = false;

function portTitle(p, selected) {
  const what = [p.hdmi ? 'video connected' : 'no video', p.usb ? 'USB connected' : 'no USB'].join(', ');
  const name = viewerCfg?.settings.port_names[p.port - 1]; // viewer.js
  return `Computer ${p.port}${name ? ` (${name})` : ''}: ${what}${selected ? ', selected' : ''}`;
}

let lastSwitch = null;

// Called by viewer.js when the names were loaded or changed.
function renamePorts() { renderSwitch(lastSwitch); }

function renderSwitch(sw) {
  // Switched on the front display or in another browser: say so here too,
  // unless the new computer's picture is already there.
  const moved = lastSwitch?.present && sw?.present && lastSwitch.port !== sw.port;
  lastSwitch = sw;
  if (moved && !switchBusy && !switching && !$('viewer').hidden && !lastVideo.startsWith('streaming')) beginSwitch(sw.port);
  window.applyMouse?.(); // viewer.js
  window.showWake?.();
  const box = $('ports');
  if (!sw || !sw.present || $('viewer').hidden) { box.hidden = true; return; }
  if (!box.childElementCount) {
    const label = document.createElement('span');
    label.textContent = 'Computer';
    box.append(label);
    for (const p of sw.ports) {
      const b = document.createElement('button');
      b.type = 'button';
      b.dataset.port = p.port;
      b.addEventListener('click', () => selectPort(p.port));
      box.append(b);
    }
  }
  for (const p of sw.ports) {
    const b = box.querySelector(`button[data-port="${p.port}"]`);
    if (!b) continue;
    const selected = p.port === sw.port;
    b.textContent = viewerCfg?.settings.port_names[p.port - 1] || p.port;
    b.setAttribute('aria-pressed', selected ? 'true' : 'false');
    b.classList.toggle('empty', !p.hdmi && !p.usb);
    b.title = portTitle(p, selected);
    b.setAttribute('aria-label', portTitle(p, selected));
    b.disabled = switchBusy;
  }
  box.hidden = false;
}

// While switching, the screen shows "SecureKVM is switching sources" until
// the browser has drawn the new computer's picture. The KVM sends none of the
// old one's after a switch. The HDMI input takes about three seconds, longer
// when the computer's display mode (EDID) was loaded and it detects the
// display again.
let switching = null; // { port, start, liveSince, timer }
const SWITCH_EMPTY_MS = 1000; // nothing connected: say so after this
const SWITCH_STABLE_MS = 500; // browsers that can't tell when a picture is drawn
const SWITCH_GIVE_UP_MS = 12000;

function beginSwitch(port) {
  endSwitch();
  switching = { port, start: Date.now(), liveSince: 0, timer: setInterval(pollStatus, 500) };
  $('switching-text').textContent = `SecureKVM is switching sources to ${portName(port)}…`;
  $('switching-sub').textContent = '';
  $('switching').hidden = false;
}

function endSwitch() {
  if (!switching) return;
  clearInterval(switching.timer);
  switching = null;
  $('switching').hidden = true;
}

// Called by pollStatus (app.js) with the video status.
function switchProgress(video) {
  if (!switching || switchBusy) return; // before the reply it is the old computer's
  const now = Date.now();
  if (String(video).startsWith('streaming')) {
    if (!switching.liveSince) switching.liveSince = now;
  } else {
    switching.liveSince = 0;
  }
  const waited = now - switching.start;
  const target = lastSwitch?.ports?.find((p) => p.port === switching.port);
  if (switching.liveSince && (canWatchPicture() ? freshPicture : now - switching.liveSince >= SWITCH_STABLE_MS)) {
    endSwitch();
  } else if (waited >= SWITCH_EMPTY_MS && target && !target.hdmi && !switching.liveSince && video !== 'switching') {
    endSwitch(); // pictureProgress (viewer.js) says that there is no picture
  } else if (waited >= SWITCH_GIVE_UP_MS) {
    endSwitch();
  } else if (waited >= 6000) {
    $('switching-sub').textContent = 'Waiting for the computer to send a picture.';
  }
}

async function selectPort(port) {
  if (switchBusy) return;
  switchBusy = true;
  input.releaseAll(); // held keys, and text that is still being sent, stay behind
  for (const b of $('ports').querySelectorAll('button')) b.disabled = true;
  setStatus(`switching to ${portName(port)}…`);
  beginSwitch(port);
  try {
    const r = await api('/api/switch', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ port }),
    });
    if (r.status === 401) { endSwitch(); stopViewer(); show('login'); return; }
    const body = await r.json().catch(() => ({}));
    if (!r.ok) {
      endSwitch();
      setStatus('switching failed: ' + (body.error || r.status));
    } else if (switching) {
      // Measured from the reply: the switch itself takes a moment.
      switching.start = Date.now();
      switching.liveSince = 0;
      if (body.redetect) {
        $('switching-sub').textContent = `Waiting for ${portName(port)} to detect its display mode.`;
      }
    }
  } finally {
    switchBusy = false;
    pollStatus();
  }
}
