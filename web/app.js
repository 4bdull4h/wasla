'use strict';
const $ = id => document.getElementById(id);
const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };
const touch = matchMedia('(pointer:coarse)').matches;
let version = '', me, es, lastId = 0, lastSeen = 0, linked = false, devices = [], unread = 0, stopped = false, prev = null;
const shown = new Map(); // cid -> عنصر الرسالة

const uid = () => Array.from(crypto.getRandomValues(new Uint8Array(12)), b => b.toString(16).padStart(2, '0')).join('');

async function api(path, body) {
  let r;
  try {
    r = await fetch(path, body === undefined ? {} : { method: 'POST', body: JSON.stringify(body) });
  } catch { throw new Error('لا يوجد اتصال بالكمبيوتر'); }
  const j = await r.json().catch(() => ({}));
  if (r.status === 401) showJoin();
  if (!r.ok) throw Object.assign(new Error(j.error || 'حدث خطأ غير متوقع'), { code: r.status });
  return j;
}
let toastT;
function toast(s) { $('toast').textContent = s; $('toast').hidden = false; clearTimeout(toastT); toastT = setTimeout(() => $('toast').hidden = true, 3500); }
const attempt = f => async (...a) => { try { await f(...a); } catch (e) { toast(e.message); } };

/* الربط */
function showJoin() { es?.close(); es = null; me = null; $('app').hidden = true; $('join').hidden = false; $('pin').focus(); }
$('pinForm').onsubmit = async e => {
  e.preventDefault();
  const pin = $('pin').value.replace(/[٠-٩]/g, d => d.charCodeAt(0) - 0x660).replace(/\D/g, '');
  try { await api('/api/pin', { pin }); $('pinErr').textContent = ''; start(); }
  catch (x) { $('pinErr').textContent = x.message; }
};

async function start() {
  try { me = await api('/api/me'); }
  catch (e) { if (e.code !== 401) setTimeout(start, 2000); return; }
  $('join').hidden = true; $('app').hidden = false;
  $('meName').textContent = me.name;
  document.querySelectorAll('[data-host]').forEach(b => b.hidden = !me.host);
  $('mNotify').hidden = !(window.isSecureContext && 'Notification' in window && Notification.permission === 'default');
  if (!touch) $('text').focus();
  muteLabel(); connect();
}

function connect() {
  es?.close();
  if (stopped) return;
  lastSeen = Date.now();
  const s = es = new EventSource('/api/events?after=' + lastId);
  const on = (k, f) => s.addEventListener(k, e => { if (s !== es) return; lastSeen = Date.now(); f(JSON.parse(e.data)); });
  s.onopen = () => { if (s === es) { linked = true; cable(); } };
  s.onerror = () => {
    if (s !== es) return;
    linked = false; cable(); s.close(); es = null;
    setTimeout(() => { if (!es && me) api('/api/me').then(() => { if (!es) connect(); }, e => { if (e.code !== 401 && !es) connect(); }); }, 1500);
  };
  on('history', ms => { ms.forEach(m => add(m)); empty(); });
  on('msg', m => { add(m, true); empty(); });
  on('devices', d => {
    devices = d; const mine = d.find(x => x.id === me.id);
    if (mine) $('meName').textContent = me.name = mine.name;
    cable(); empty(); if ($('pairDlg').open) devList();
  });
  on('clear', () => { $('log').replaceChildren(); shown.clear(); prev = null; empty(); });
  on('ping', () => {});
  on('version', v => { if (!version) version = v; else if (v !== version && !$('text').value) location.reload(); });
}
// الجوال يوقف الاتصال في الخلفية دون إشعار، فنتحقق عند العودة
setInterval(() => { if (es && Date.now() - lastSeen > 25000) { linked = false; cable(); connect(); } }, 5000);
document.addEventListener('visibilitychange', () => {
  if (document.hidden) return;
  unread = 0; document.title = 'وصلة';
  if (me && Date.now() - lastSeen > 12000) connect();
});
addEventListener('online', () => me && connect());

function cable() {
  const others = devices.filter(d => d.id !== me?.id), live = others.filter(d => d.online);
  const ok = linked && live.length > 0;
  $('cable').classList.toggle('on', ok);
  $('cableText').textContent = stopped ? 'متوقف' : !linked ? 'منقطع' : ok ? 'متصل' : others.length ? 'غير متصل الآن' : 'لا يوجد جهاز';
  const p = $('peer'); p.classList.toggle('off', !ok);
  const list = live.length ? live : others;
  p.textContent = list.length > 1 ? `${list.length} أجهزة` : list[0]?.name || 'الجهاز الآخر';
  p.title = list.map(d => d.name).join('، ');
}

function empty() {
  const old = $('log').querySelector('.empty');
  if (shown.size) { old?.remove(); return; }
  const paired = devices.some(d => d.id !== me.id);
  const key = String(paired);
  if (old?.dataset.k === key) return;
  old?.remove();
  const d = el('div', 'empty'); d.dataset.k = key;
  if (me.host && !paired) {
    const b = el('button', 'primary', 'ربط جهاز'); b.onclick = attempt(openPair);
    d.append(el('h1', '', 'اربط جوالك أو جهازك الثاني'), el('p', '', 'لا يحتاج الجهاز الآخر إلى تثبيت شيء. يكفي مسح رمز QR والبدء بالإرسال.'), b);
  } else d.append(el('h1', '', 'الجهازان مرتبطان'), el('p', '', touch ? 'اكتب رسالة أو اضغط المشبك لإرسال صور وملفات.' : 'اكتب رسالة، أو اسحب الملفات إلى هنا، أو الصق صورة مباشرة.'));
  $('log').append(d);
}

/* عرض الرسائل */
const size = n => { const u = ['بايت', 'ك.ب', 'م.ب', 'ج.ب']; let i = 0; while (n >= 1024 && i < 3) { n /= 1024; i++; } return `${n.toLocaleString('en', { maximumFractionDigits: i ? 1 : 0 })} ${u[i]}`; };
const time = t => new Date(t).toLocaleTimeString('ar-SA-u-nu-latn', { hour: 'numeric', minute: '2-digit' });
function linkify(box, s) {
  const re = /\b(?:https?:\/\/|www\.)[^\s<>"'،؛]+/gi; let i = 0, m;
  while (m = re.exec(s)) {
    let u = m[0].replace(/[.,;:!?؟]+$/, '');
    while (u.endsWith(')') && u.split(')').length > u.split('(').length) u = u.slice(0, -1);
    box.append(s.slice(i, m.index));
    const a = el('a', '', u); a.href = /^www/i.test(u) ? 'https://' + u : u; a.target = '_blank'; a.rel = 'noopener noreferrer'; a.dir = 'ltr';
    box.append(a); i = re.lastIndex = m.index + u.length;
  }
  box.append(s.slice(i));
}
async function copy(s) {
  try { await navigator.clipboard.writeText(s); }
  catch { // المتصفح يمنع الحافظة الحديثة على عناوين http
    const t = el('textarea'); t.value = s; t.readOnly = true; t.style.cssText = 'position:fixed;top:0;opacity:0';
    (document.querySelector('dialog[open]') || document.body).append(t); t.select(); t.setSelectionRange(0, s.length);
    const ok = document.execCommand('copy'); t.remove();
    if (!ok) return toast('تعذر النسخ. حدد النص وانسخه يدوياً.');
  }
  toast('تم النسخ');
}
const ICON = 'M14 3H6v18h12V7zM14 3v4h4M12 11v6M9 14.5l3 3 3-3';
function fileRow(name, sub, href) {
  const r = el(href ? 'a' : 'div', 'file'); if (href) { r.href = href; r.setAttribute('download', name); }
  const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg'); s.setAttribute('viewBox', '0 0 24 24');
  const p = document.createElementNS(s.namespaceURI, 'path'); p.setAttribute('d', ICON); s.append(p);
  const b = el('b', '', name); b.dir = 'auto'; const box = el('span'); box.append(b, el('small', '', sub)); r.append(s, box); return r;
}
const atEnd = () => { const l = $('log'); return l.scrollHeight - l.scrollTop - l.clientHeight < 120; };
const toEnd = () => { $('log').scrollTop = $('log').scrollHeight; };

function frame(m) {
  const mine = m.dev === me.id, day = new Date(m.ts).toDateString();
  if (prev?.day !== day) $('log').append(el('div', 'day', new Date(m.ts).toLocaleDateString('ar-SA-u-ca-gregory-nu-latn', { weekday: 'long', day: 'numeric', month: 'long' })));
  const first = prev?.day !== day || prev.dev !== m.dev;
  const w = el('article', `m ${mine ? 'mine' : 'theirs'}${first ? ' first' : ''}`);
  if (first && !mine) w.append(el('div', 'who', m.name));
  w.append(el('div', 'b'), el('div', 'meta'));
  prev = { dev: m.dev, day }; $('log').append(w); return w;
}
function fill(w, m) {
  const b = w.querySelector('.b'), meta = w.querySelector('.meta'); b.replaceChildren(); meta.replaceChildren(el('span', '', time(m.ts)));
  if (m.file) {
    const u = '/f/' + m.id, kind = m.file.type.split('/')[0];
    if (kind) {
      b.classList.add('media'); let v;
      if (kind === 'image') { v = el('a'); v.href = u + '?v'; v.target = '_blank'; const i = el('img'); i.alt = m.file.name; i.onload = () => { if (w._stick) toEnd(); }; i.onerror = () => v.remove(); i.src = u + '?v'; v.append(i); }
      else { v = el(kind); v.controls = true; v.preload = 'metadata'; v.src = u + '?v'; v.onerror = () => v.remove(); }
      b.append(v);
    }
    b.append(fileRow(m.file.name, `${size(m.file.size)}، اضغط للتنزيل`, u));
  } else {
    const t = el('div', 't'); t.dir = 'auto'; linkify(t, m.text); b.append(t);
    const c = el('button', '', 'نسخ'); c.onclick = () => copy(m.text); meta.append(c);
  }
}
function add(m, live) {
  lastId = Math.max(lastId, m.id);
  if (m.nudge) return addNudge(m, live);
  const stick = atEnd() || m.dev === me.id; let w = shown.get(m.cid);
  if (w?.dataset.id) return;
  $('log').querySelector('.empty')?.remove();
  if (!w) { w = frame(m); shown.set(m.cid, w); }
  w.dataset.id = m.id; w._stick = stick; fill(w, m);
  if (stick) toEnd();
  if (live && m.dev !== me.id && (document.hidden || !document.hasFocus())) {
    if (document.hidden) document.title = `(${++unread}) وصلة`;
    if (window.isSecureContext && 'Notification' in window && Notification.permission === 'granted') {
      const n = new Notification(m.name, { body: m.file ? m.file.name : m.text.slice(0, 120), icon: '/icon.png' }); n.onclick = () => { window.focus(); n.close(); };
    }
  }
}

/* التنبيه */
const TONES = { bell: 'جرس', horn: 'بوري', chime: 'نغمة هادئة', knock: 'طرق باب' };
let audio; const bufs = {};
// المتصفح لا يسمح بالصوت إلا بعد أول لمسة داخل الصفحة
async function unlock() {
  audio ??= new (window.AudioContext || window.webkitAudioContext)();
  if (audio.state !== 'running') audio.resume();
  for (const t in TONES) bufs[t] ??= fetch(`/sounds/${t}.wav`).then(r => r.arrayBuffer()).then(b => audio.decodeAudioData(b)).catch(() => { delete bufs[t]; });
}
addEventListener('pointerdown', unlock); addEventListener('keydown', unlock);
async function play(tone, vol) {
  const b = audio && await bufs[tone]; if (!b) return;
  if (audio.state !== 'running') await Promise.race([audio.resume(), new Promise(r => setTimeout(r, 300))]);
  if (audio.state !== 'running') return;
  const s = audio.createBufferSource(), g = audio.createGain(); s.buffer = b; g.gain.value = vol; s.connect(g).connect(audio.destination); s.start();
}
function addNudge(m, live) {
  if (shown.has(m.cid)) return;
  const mine = m.dev === me.id, stick = atEnd() || mine;
  $('log').querySelector('.empty')?.remove();
  const e = el('div', 'nudge', `${mine ? 'أرسلت تنبيهاً' : `${m.name} نبّهك`} (${TONES[m.nudge] || 'تنبيه'}) ${time(m.ts)}`);
  $('log').append(e); shown.set(m.cid, e); if (prev) prev = { day: prev.day }; if (stick) toEnd();
  if (!live || mine) return;
  if (!me.mute) { if (!me.nativeSound) play(m.nudge, 1); try { navigator.vibrate?.([200, 100, 200]); } catch {} }
  $('alertT').textContent = `${m.name} ينبّهك`;
  $('alert').hidden = true; void $('alert').offsetWidth; $('alert').hidden = false; $('alertNo').focus();
  if (document.hidden) document.title = `(${++unread}) وصلة`;
  if (!me.nativeSound && !document.hasFocus() && window.isSecureContext && 'Notification' in window && Notification.permission === 'granted') new Notification(`${m.name} ينبّهك`, { icon: '/icon.png' });
}
const closeAlert = () => { $('alert').hidden = true; if (!touch) $('text').focus(); };
$('alertNo').onclick = closeAlert;
$('alertHere').onclick = () => { closeAlert(); sendText('أنا هنا'); };
const tones = o => { $('tones').hidden = !o; $('nudge').setAttribute('aria-expanded', o); };
$('nudge').onclick = e => { e.stopPropagation(); menu(false); tones($('tones').hidden); };
document.querySelectorAll('[data-tone]').forEach(b => b.onclick = attempt(async () => {
  const r = await api('/api/nudge', { cid: uid(), tone: b.dataset.tone });
  play(b.dataset.tone, .3); toast(r.reached ? 'وصل التنبيه' : 'الجهاز الآخر غير متصل الآن. سيرى التنبيه في المحادثة عند عودته.');
}));
const muteLabel = () => { $('mMute').textContent = me.mute ? 'تشغيل صوت التنبيهات' : 'كتم صوت التنبيهات'; };
$('mMute').onclick = attempt(async () => { me.mute = (await api('/api/mute', { mute: !me.mute })).Mute; muteLabel(); toast(me.mute ? 'كُتم صوت التنبيهات على هذا الجهاز' : 'عاد صوت التنبيهات'); });

/* الإرسال */
const draft = () => { const cid = uid(); $('log').querySelector('.empty')?.remove(); const w = frame({ dev: me.id, ts: Date.now() }); shown.set(cid, w); return [cid, w]; };
function failed(w, msg, retry) {
  const meta = w.querySelector('.meta'), b = el('button', '', 'إعادة المحاولة'); b.onclick = retry;
  meta.replaceChildren(el('span', 'bad', msg), b); toEnd();
}
function sendText(text) {
  const [cid, w] = draft(); const t = el('div', 't', text); t.dir = 'auto'; w.querySelector('.b').append(t); toEnd();
  const go = async () => {
    w.querySelector('.meta').replaceChildren(el('span', '', 'جارٍ الإرسال'));
    try { add(await api('/api/send', { cid, text })); } catch (e) { failed(w, `لم تُرسل. ${e.message}`, go); }
  };
  go();
}
let queue = Promise.resolve();
function sendFiles(list) {
  for (const f of list) {
    const [cid, w] = draft(), b = w.querySelector('.b'), meta = w.querySelector('.meta');
    let dead = false, xhr = null;
    const cancel = () => { dead = true; xhr?.abort(); w.remove(); shown.delete(cid); prev = null; empty(); };
    const go = () => {
      const row = fileRow(f.name, size(f.size)), bar = el('progress'); bar.max = 1; bar.value = 0; bar.setAttribute('aria-label', 'تقدم الإرسال');
      b.replaceChildren(row); row.lastChild.append(bar);
      const st = el('span', '', 'في الانتظار'), x = el('button', '', 'إلغاء'); x.onclick = cancel; meta.replaceChildren(st, x);
      queue = queue.then(() => dead ? 0 : new Promise(done => {
        xhr = new XMLHttpRequest(); xhr.open('POST', '/api/upload'); xhr.setRequestHeader('X-Name', encodeURIComponent(f.name)); xhr.setRequestHeader('X-Cid', cid); xhr.setRequestHeader('Content-Type', 'application/octet-stream');
        xhr.upload.onprogress = e => { bar.value = e.loaded / (e.total || 1); st.textContent = `${Math.floor(bar.value * 100)}%`; };
        xhr.onload = () => { let j = {}; try { j = JSON.parse(xhr.responseText); } catch {} if (xhr.status === 200) add(j); else failed(w, j.error || 'لم يُرسل الملف.', go); };
        xhr.onerror = () => failed(w, 'لم يُرسل الملف. تحقق من الاتصال.', go);
        xhr.onloadend = done; xhr.send(f);
      }));
    };
    go(); toEnd();
  }
}
const grow = () => { const t = $('text'); t.style.height = 'auto'; t.style.height = t.scrollHeight + 2 + 'px'; };
$('text').oninput = grow;
$('text').onkeydown = e => { if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && !touch) { e.preventDefault(); $('form').requestSubmit(); } };
$('form').onsubmit = e => { e.preventDefault(); const v = $('text').value.trim(); if (!v) return; $('text').value = ''; grow(); sendText(v); $('text').focus(); };
$('attach').onclick = () => $('files').click();
$('files').onchange = e => { sendFiles([...e.target.files]); e.target.value = ''; };
addEventListener('paste', e => { const f = [...(e.clipboardData?.files || [])]; if (f.length && me && !document.querySelector('dialog[open]')) { e.preventDefault(); sendFiles(f); } });
let depth = 0; const hasFiles = e => me && e.dataTransfer?.types.includes('Files');
addEventListener('dragenter', e => { if (hasFiles(e)) { depth++; $('drop').hidden = false; } });
addEventListener('dragleave', e => { if (hasFiles(e) && --depth <= 0) { depth = 0; $('drop').hidden = true; } });
addEventListener('dragover', e => { if (hasFiles(e)) e.preventDefault(); });
addEventListener('drop', async e => {
  if (!hasFiles(e)) return; e.preventDefault(); depth = 0; $('drop').hidden = true;
  const items = [...e.dataTransfer.items].filter(i => i.kind === 'file');
  const dirs = items.filter(i => i.webkitGetAsEntry?.()?.isDirectory).length;
  sendFiles(items.filter(i => !i.webkitGetAsEntry?.()?.isDirectory).map(i => i.getAsFile()).filter(Boolean));
  if (dirs) toast('المجلدات لا تُرسل مباشرة. اضغط المجلد في ملف zip ثم أرسله.');
});

/* القائمة والنوافذ */
const menu = o => { $('menu').hidden = !o; $('menuBtn').setAttribute('aria-expanded', o); };
$('menuBtn').onclick = e => { e.stopPropagation(); tones(false); menu($('menu').hidden); };
addEventListener('click', () => { menu(false); tones(false); });
addEventListener('keydown', e => { if (e.key === 'Escape') { menu(false); tones(false); if (!$('alert').hidden) closeAlert(); } });
function ask(h, p, yes) {
  $('askH').textContent = h; $('askP').textContent = p; $('askYes').textContent = yes; const d = $('askDlg'); d.returnValue = ''; d.showModal();
  return new Promise(r => d.onclose = () => r(d.returnValue === 'yes'));
}
let pairing;
async function openPair() {
  pairing = await api('/api/pairing');
  if (!pairing.ips.length) throw new Error('الكمبيوتر غير متصل بشبكة منزلية. وصّله بالراوتر ثم أعد المحاولة.');
  $('ipSel').replaceChildren(...pairing.ips.map(i => el('option', '', i)));
  $('ipRow').hidden = pairing.ips.length < 2; drawQR(); devList();
  if (!$('pairDlg').open) $('pairDlg').showModal();
}
function drawQR() {
  const base = `http://${$('ipSel').value}:${pairing.port}`;
  $('addr').textContent = base; $('pinShow').textContent = pairing.pin;
  const q = qrcode(0, 'M'); q.addData(`${base}/j/${pairing.token}`); q.make();
  const c = $('qr'), g = c.getContext('2d'), n = q.getModuleCount(), k = Math.floor(400 / (n + 8)), o = Math.floor((400 - n * k) / 2);
  g.fillStyle = '#fff'; g.fillRect(0, 0, 400, 400); g.fillStyle = '#000';
  for (let y = 0; y < n; y++) for (let x = 0; x < n; x++) if (q.isDark(y, x)) g.fillRect(o + x * k, o + y * k, k, k);
}
$('ipSel').onchange = drawQR;
function devList() {
  $('devs').replaceChildren(...devices.filter(d => !d.host).map(d => {
    const r = el('div'), n = el('span', '', d.name + ' '), b = el('button', '', 'إزالة');
    n.append(el('small', '', d.online ? 'متصل' : 'غير متصل'));
    b.onclick = attempt(async () => { await api('/api/remove', { id: d.id }); await openPair(); });
    r.append(n, b); return r;
  }));
}
const openName = () => { $('nameIn').value = me.name; $('nameErr').textContent = ''; $('nameDlg').showModal(); $('nameIn').select(); };
$('meBtn').onclick = $('mName').onclick = openName; $('nameNo').onclick = () => $('nameDlg').close();
$('nameForm').onsubmit = async e => { e.preventDefault(); try { await api('/api/name', { name: $('nameIn').value }); $('nameDlg').close(); } catch (x) { $('nameErr').textContent = x.message; } };
$('mPair').onclick = attempt(openPair);
$('copyInvite').onclick = async () => {
  await copy(`http://${$('ipSel').value}:${pairing.port}/j/${pairing.token}`);
  const b = $('copyInvite'); b.textContent = 'تم نسخ الرابط'; setTimeout(() => b.textContent = 'نسخ رابط الدعوة', 2500);
};
/* المجلد المشترك */
async function loadShared() {
  const fs = await api('/api/files');
  $('shList').replaceChildren(...(fs.length ? fs.map(f => fileRow(f.name, `${size(f.size)}، ${new Date(f.ts).toLocaleDateString('ar-SA-u-ca-gregory-nu-latn', { day: 'numeric', month: 'long' })}`, '/s/' + encodeURIComponent(f.name)))
    : [el('p', '', 'المجلد فارغ. أضف ملفاً ليظهر على الجهازين.')]));
}
$('mShared').onclick = attempt(async () => {
  $('shP').textContent = me.host ? 'أي ملف تضعه في هذا المجلد يستطيع الجهاز الآخر تنزيله.' : 'اضغط أي ملف لتنزيله على جهازك.';
  await loadShared(); $('shDlg').showModal();
});
$('shOpen').onclick = attempt(() => api('/api/folder', {}));
$('shAdd').onclick = () => { $('shDlg').close(); $('files').click(); };
setInterval(() => { if ($('shDlg').open && !document.hidden) loadShared().catch(() => {}); }, 4000);
$('mNotify').onclick = async () => { await Notification.requestPermission(); $('mNotify').hidden = Notification.permission !== 'default'; };
$('mClear').onclick = attempt(async () => { if (await ask('مسح المحادثة؟', 'تُحذف الرسائل من كل الأجهزة ولا يمكن استرجاعها. الملفات المستلمة تبقى في مجلدها على الكمبيوتر.', 'مسح المحادثة')) await api('/api/clear', {}); });
$('mQuit').onclick = attempt(async () => {
  if (!await ask('إيقاف البرنامج؟', 'لن تصل رسائل أو ملفات من الأجهزة الأخرى حتى تشغّل وصلة من جديد.', 'إيقاف البرنامج')) return;
  await api('/api/quit', {}); stopped = true; linked = false; es?.close(); es = null; cable(); toast('توقف البرنامج. يمكنك إغلاق هذه النافذة.');
});
start();
