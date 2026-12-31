'use strict';
// Địa chỉ chỉ mang vé dùng một lần; token thật nằm trong bộ nhớ của cửa sổ này.
let TOKEN = sessionStorage.getItem('token') || '';
async function hello() {
  const ticket = location.hash.slice(1);
  if (!ticket) return;
  history.replaceState(null, '', '/');
  const r = await fetch('/api/hello', {method: 'POST', body: JSON.stringify({ticket})});
  if (r.ok) sessionStorage.setItem('token', TOKEN = (await r.json()).token);
}
const $ = s => document.querySelector(s);
const main = $('#main');

async function api(name, body) {
  let r;
  try {
    r = await fetch('/api/' + name, {
      method: body ? 'POST' : 'GET', headers: {'X-Token': TOKEN}, body: body && JSON.stringify(body)});
  } catch { throw new Error('Mất kết nối với WinCare. Hãy đóng cửa sổ và mở lại'); }
  if (r.status === 403) throw new Error('Phiên đã hết hạn. Hãy đóng cửa sổ và mở lại');
  const d = await r.json();
  if (!r.ok) throw new Error(d.error);
  return d;
}

// h() dựng phần tử bằng textContent: tên dịch vụ, tên file lấy từ máy không
// bao giờ được diễn giải thành HTML.
function h(tag, attrs, ...kids) {
  const [name, ...cls] = tag.split('.');
  const e = document.createElement(name || 'div');
  if (cls.length) e.className = cls.join(' ');
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
    else if (k === 'width') e.style.width = v;
    else if (k in e && typeof v === 'boolean') e[k] = v;
    else e.setAttribute(k, v);
  }
  e.append(...kids.flat(3).filter(k => k != null && k !== false));
  return e;
}

const nf = (n, d = 0) => Number(n).toLocaleString('vi-VN', {maximumFractionDigits: d});
function size(b) {
  const u = ['B', 'KB', 'MB', 'GB', 'TB']; let i = 0; b = Number(b) || 0;
  while (b >= 1024 && i < 4) { b /= 1024; i++; }
  return nf(b, b < 10 && i ? 1 : 0) + ' ' + u[i];
}
const date = ms => new Date(ms).toLocaleDateString('vi-VN');

function toast(msg, err) {
  const t = h('div.toast' + (err ? '.err' : ''), {}, msg);
  $('#toasts').append(t);
  setTimeout(() => t.remove(), err ? 9000 : 5000);
}

// ---------- Duyệt trước khi sửa/xóa ----------
// Mọi thay đổi đi qua đây: máy chủ lập danh sách, bạn xem và bỏ bớt mục, chỉ
// khi bấm duyệt thì đúng danh sách đó mới được thực thi. Trả về null nếu hủy.
async function review(request, title, yes) {
  const plan = await api('plan', request);
  const files = plan.groups.length > 0;
  if (!files && !plan.actions.length) { toast('Không có gì cần thay đổi'); return null; }
  const d = $('#review'), body = $('#rv-body'), ok = $('#rv-yes'), no = $('#rv-no'), foot = $('#rv-foot');
  const ex = new Set();
  d.className = files ? 'files' : '';
  $('#rv-title').textContent = title; foot.textContent = '';
  $('#rv-sub').textContent = files
    ? [plan.recycle ? 'Đây là toàn bộ những gì sẽ chuyển vào thùng rác. Bỏ chọn thứ bạn muốn giữ.' : 'Đây là toàn bộ những gì sẽ bị xóa hẳn, không vào thùng rác. Bỏ chọn thứ bạn muốn giữ.', ...plan.warn].join(' ')
    : 'Xem kỹ từng thay đổi. Chưa có gì được thực hiện cho tới khi bạn duyệt.';
  if (files) reviewFiles(plan, ex, body, ok, foot);
  else {
    ok.textContent = yes; ok.disabled = false;
    body.replaceChildren(...plan.actions.map(a => h('div.act', {}, h('strong', {}, a.title), h('dl', {},
      h('dt', {}, a.before || a.after ? 'Vị trí' : 'Lệnh chạy'), h('dd', {}, a.where),
      a.before || a.after ? [h('dt', {}, 'Hiện tại'), h('dd', {}, a.before || '(trống)'), h('dt', {}, 'Sau khi đổi'), h('dd.to', {}, a.after || '(trống)')] : null,
      a.note && [h('dt', {}, 'Ghi chú'), h('dd', {}, a.note)]))));
    if (request.kind !== 'tool' && request.kind !== 'undo' && request.kind !== 'wifi' && request.kind !== 'monitor') foot.textContent = 'Có thể khôi phục trong mục Hoàn tác' + (request.stop ? ', trừ việc dừng dịch vụ.' : '.');
  }
  d.showModal(); no.focus();
  const go = await new Promise(done => {
    ok.onclick = () => done(true); no.onclick = () => done(false); d.oncancel = e => { e.preventDefault(); done(false); };
  });
  if (!go) { d.close(); api('cancel', {plan: plan.plan}).catch(() => {}); return null; }
  ok.disabled = no.disabled = true; ok.textContent = 'Đang thực hiện';
  try { return await api('approve', {plan: plan.plan, exclude: [...ex]}); }
  finally { d.close(); no.disabled = false; }
}

function reviewFiles(plan, ex, body, ok, foot) {
  let cur = 0, shown = 0, last = null, seq = 0, timer;
  const side = h('div.groups'), paths = h('div.paths'), more = h('button.btn', {type: 'button', onclick: () => page(false)}, 'Xem thêm');
  const q = h('input', {type: 'search', placeholder: 'Tìm trong danh sách', 'aria-label': 'Tìm trong danh sách', oninput: () => { clearTimeout(timer); timer = setTimeout(() => page(true), 150); }});
  const dirOf = p => p.slice(0, Math.max(p.lastIndexOf('\\'), 2));
  const covered = p => { for (let x = p; x.length > 2; x = dirOf(x)) { if (ex.has(x)) return x; if (x === dirOf(x)) break; } return ''; };
  const items = o => api('items', {plan: plan.plan, group: cur, exclude: [...ex], query: q.value, offset: o, limit: 300});
  const label = t => `${nf(t.files)} file` + (t.dirs ? `, ${nf(t.dirs)} thư mục` : '');

  const totals = ts => {
    const s = ts.reduce((a, t) => ({files: a.files + t.files, dirs: a.dirs + t.dirs, bytes: a.bytes + t.bytes}), {files: 0, dirs: 0, bytes: 0});
    ok.disabled = !(s.files + s.dirs);
    ok.textContent = ok.disabled ? 'Chưa chọn gì' : `Duyệt và ${plan.recycle ? 'chuyển vào thùng rác' : 'xóa hẳn'} ${label(s)} (${size(s.bytes)})`;
    side.replaceChildren(...plan.groups.map((g, i) => h('div' + (i === cur ? '.on' : '') + (ex.has(g.root) ? '.out' : ''), {},
      h('input', {type: 'checkbox', checked: !ex.has(g.root), 'aria-label': 'Xóa nhóm ' + g.root, onchange: e => toggle(g.root, e.target.checked)}),
      h('button', {type: 'button', onclick: () => { cur = i; q.value = ''; page(true); }}, g.name, h('small', {}, g.root), h('small', {}, `${label(ts[i])}, ${size(ts[i].bytes)}`)))));
  };
  // Đồng bộ dấu tích theo tập bỏ chọn: bỏ thư mục thì mọi thứ bên trong cũng bỏ.
  const paint = () => { for (const l of paths.querySelectorAll('label')) {
    const c = l.firstChild, by = ex.has(plan.groups[cur].root) ? plan.groups[cur].root : covered(l.dataset.p);
    c.checked = !by; c.disabled = !!by && by !== l.dataset.p; l.classList.toggle('out', !!by);
  } };
  const toggle = async (p, on) => {
    on ? ex.delete(p) : ex.add(p); paint(); ok.disabled = true;
    const n = ++seq;
    try { const r = await items(1e9); if (n === seq) totals(r.totals); } catch (e) { toast(e.message, true); }
  };
  const line = (p, text, cls, right) => { const l = h('label' + cls, {title: p}, h('input', {type: 'checkbox', onchange: e => toggle(p, e.target.checked)}), h('span', {}, text), right && h('span.num.mute.nw', {style: 'flex:none'}, right)); l.dataset.p = p; return l; };
  const page = async fresh => {
    if (fresh) { shown = 0; last = null; }
    const n = ++seq; let r;
    try { r = await items(shown); } catch (e) { return toast(e.message, true); }
    if (n !== seq) return;
    if (fresh) { paths.replaceChildren(); paths.scrollTop = 0; }
    more.remove(); totals(r.totals);
    for (const x of r.rows) {
      const dir = dirOf(x.path);
      if (dir !== last) { paths.append(line(dir, dir, '.folder')); last = dir; }
      paths.append(line(x.path, x.path.slice(dir.length + 1) + (x.dir ? ' (thư mục)' : ''), '', x.dir ? '' : size(x.size)));
    }
    shown += r.rows.length; paint();
    if (shown < r.matched) { more.textContent = `Xem thêm (còn ${nf(r.matched - shown)} mục)`; paths.append(more); }
    if (!r.matched) paths.append(empty('Không có mục nào khớp.'));
  };
  const copy = btn('Sao chép danh sách', async () => {
    const out = [];
    for (let g = 0; g < plan.groups.length; g++) {
      const r = await api('items', {plan: plan.plan, group: g, exclude: [], query: '', offset: 0, limit: 1e9});
      out.push(`# ${plan.groups[g].name}: ${plan.groups[g].root}`, ...r.rows.filter(x => !ex.has(plan.groups[g].root) && !covered(x.path)).map(x => `${x.path}${x.dir ? '\\' : '\t' + x.size}`), '');
    }
    await navigator.clipboard.writeText(out.join('\r\n')); foot.textContent = 'Đã sao chép danh sách, dán vào Notepad để lưu.';
  });
  body.replaceChildren(side, h('div.list', {}, h('div.tools', {}, q, copy), paths));
  ok.disabled = true; ok.textContent = 'Đang tải danh sách'; page(true);
}

// Khóa nút trong lúc chạy để không bấm trùng, báo lỗi nếu có.
async function run(btn, fn) {
  btn.disabled = true;
  try { return await fn(); }
  catch (e) { toast(e.message, true); }
  finally { btn.disabled = false; }
}

// ---------- Trạng thái dùng chung ----------
const S = {info: {}, scans: {}, picked: null, timers: []};
const cache = {};
const load = (name, fresh) => {
  if (fresh || !cache[name]) {
    const p = cache[name] = api(name);
    p.catch(() => { if (cache[name] === p) delete cache[name]; });
  }
  return cache[name];
};
const every = (ms, fn) => { fn(); S.timers.push(setInterval(() => { if (!document.hidden) fn(); }, ms)); };

const head = (title, sub, ...acts) => h('div.head', {}, h('div', {}, h('h1', {}, title), sub && h('p.sub', {}, sub)), acts.length ? h('div.acts', {}, acts) : null);
const btn = (label, fn, cls = '') => { const b = h('button.btn' + cls, {type: 'button', onclick: () => run(b, () => fn(b))}, label); return b; };
const elevate = () => api('elevate', {});
const adminNote = what => S.info.admin ? null : h('div.note', {}, h('span', {}, what), btn('Mở lại với quyền quản trị', elevate));
const empty = t => h('div.empty', {}, t);

const driveLevel = d => { const f = d.free / d.total; return f < .08 ? 'bad' : f < .15 ? 'warn' : ''; };
const driveName = d => d.path.slice(0, 2) + (d.label ? ' ' + d.label : '');
function driveBar(d) {
  return h('div.bar.' + (driveLevel(d) || 'fine'), {}, h('i', {width: (1 - d.free / d.total) * 100 + '%'}));
}

// ---------- Đánh giá tình trạng ----------
const PNP = {1: 'chưa cấu hình đúng', 10: 'không khởi động được', 12: 'thiếu tài nguyên', 14: 'cần khởi động lại máy', 18: 'cần cài lại driver', 28: 'chưa cài driver', 31: 'hoạt động không đúng', 39: 'driver hỏng hoặc thiếu', 43: 'thiết bị báo lỗi', 52: 'driver chưa được ký'};
const problems = hw => (hw.problems || []).filter(p => p.code !== 22); // 22 = người dùng tự tắt

const HEALTH = {good: 'Tốt', warn: 'Cảnh báo', bad: 'Nguy hiểm'};
const hot = d => { const t = d.smart?.temp ?? -1000, lim = d.smart?.kind === 'NVMe' ? 70 : d.smart?.rpm > 1 ? 50 : 60; return t >= lim; };
const diskName = d => `${d.model || 'Ổ ' + d.num}${d.letters.length ? ' (' + d.letters.join(' ') + ')' : ''}`;
const wearOf = b => b && b.design ? Math.max(0, Math.round((1 - b.full / b.design) * 100)) : null;

const attention = [
  async () => (await load('drives')).filter(d => !d.cloud && driveLevel(d)).map(d => ({lv: driveLevel(d), t: `Ổ ${driveName(d)} chỉ còn trống ${size(d.free)}`,
    d: 'Windows cần chỗ trống để cập nhật và chạy mượt', go: ['Xem gì chiếm chỗ', () => { S.path = d.path; S.at = null; go('space'); }]})),
  async () => (await load('disks')).filter(d => d.smart && d.smart.health !== 'good').map(d => ({lv: d.smart.health, t: 'Ổ cứng ' + diskName(d),
    d: d.smart.reasons.join('. ') + '. Hãy sao lưu dữ liệu quan trọng', go: ['Xem ổ cứng', () => { S.disk = d.num; go('disks'); }]})),
  async () => (await load('disks')).filter(hot).map(d => ({lv: 'warn', t: `Ổ cứng ${diskName(d)} đang nóng ${d.smart.temp} °C`, d: 'Kiểm tra quạt và luồng gió', go: ['Xem ổ cứng', () => { S.disk = d.num; go('disks'); }]})),
  async () => (await healthRows()).filter(x => x.lv === 'warn' || x.lv === 'bad').filter(x => x.id !== 'disk').map(x => ({lv: x.lv, t: `${x.name}: ${x.state}`, d: x.why, go: ['Xem sức khỏe', () => go('hardware')]})),
  async () => problems(await load('hardware')).map(p => ({lv: 'warn', t: p.name, d: 'Thiết bị ' + (PNP[p.code] || 'gặp lỗi mã ' + p.code), go: ['Mở Device Manager', () => api('settings', {id: 'devices'})]})),
  async () => { const w = wearOf((await load('hardware')).battery); return w >= 25 ? [{lv: w >= 40 ? 'bad' : 'warn', t: `Pin đã chai ${w}%`, d: 'Thời gian dùng pin sẽ ngắn hơn hẳn lúc mới'}] : []; },
  async () => { const days = (Date.now() / 1000 - (await api('live')).boot) / 86400; return days > 10 ? [{lv: 'warn', t: `Máy chưa khởi động lại ${nf(days)} ngày`, d: 'Khởi động lại giúp giải phóng bộ nhớ và hoàn tất cập nhật'}] : []; },
  async () => { const n = (await load('startup')).filter(x => x.enabled && !x.missing).length; return n > 8 ? [{lv: 'warn', t: `${n} ứng dụng chạy cùng Windows`, d: 'Tắt bớt để máy khởi động nhanh hơn', go: ['Chọn mục cần tắt', () => go('startup')]}] : []; },
  async () => { const z = (await api('live')).samples.at(-1); return z?.ram >= 85 ? [{lv: 'warn', t: `RAM đã dùng ${nf(z.ram)}%`, d: 'Xem ứng dụng, tab hoặc dịch vụ nào đang chiếm nhiều nhất', go: ['Xem bộ nhớ', () => go('memory')]}] : []; },
  async () => { const n = (await load('leftovers')).length; return n ? [{lv: 'warn', t: `${n} thiết lập thừa`, d: 'Mục trỏ tới file hoặc thư mục không còn tồn tại', go: ['Xem', () => go('apps')]}] : []; },
  async () => { const n = (await load('services')).filter(s => s.suggest).length; return n ? [{lv: 'warn', t: `${n} dịch vụ có thể dừng bớt`, d: 'Đang chạy nền nhưng phần lớn máy cá nhân không cần', go: ['Xem', () => go('services')]}] : []; },
  async () => { const cs = (await load('clean')).filter(c => c.default); await Promise.all(cs.map(scan));
    const b = cs.reduce((a, c) => a + (S.scans[c.id]?.bytes || 0), 0);
    return b > 500 * 2 ** 20 ? [{lv: 'warn', t: `Có thể dọn ${size(b)} file tạm`, d: 'Chỉ gồm các hạng mục an toàn', go: ['Mở dọn dẹp', () => go('clean')]}] : []; },
];

// ---------- Trang: Tổng quan ----------
function lane(name) {
  const NS = 'http://www.w3.org/2000/svg', svg = document.createElementNS(NS, 'svg');
  svg.setAttribute('viewBox', '0 0 89 100'); svg.setAttribute('preserveAspectRatio', 'none'); svg.setAttribute('aria-hidden', 'true');
  const mk = c => { const p = document.createElementNS(NS, 'path'); p.setAttribute('class', c); svg.append(p); return p; };
  const area = mk('area'), l2 = mk('l2'), l1 = mk('l1'), val = h('b'), extra = h('div.extra');
  const line = (s, f, max) => s.map((p, i) => `${i ? 'L' : 'M'}${90 - s.length + i} ${(97 - Math.min(1, f(p) / max) * 90).toFixed(1)}`).join('');
  return {el: h('div.lane', {}, h('span', {}, name), h('div', {}, val, extra), svg),
    draw(s, max, v, unit, ex, f1, f2) {
      val.replaceChildren(v, h('small', {}, unit)); extra.textContent = ex;
      const d = line(s, f1, max);
      l1.setAttribute('d', d); area.setAttribute('d', `${d}L89 100L${90 - s.length} 100Z`);
      l2.setAttribute('d', f2 ? line(s, f2, max) : '');
    }};
}
const split = b => size(b).split(' ');
const gpuLine = g => [g.temp ? nf(g.temp) + ' °C' : null, g.total > 5e8 ? `${size(g.used)} / ${size(g.total)}` : `RAM chung ${size(g.shared)}`].filter(Boolean).join(', ');

function overview(page) {
  const L = {cpu: lane('CPU'), ram: lane('RAM'), disk: lane('Ổ đĩa'), net: lane('Mạng')};
  const lanes = h('div.lanes', {}, Object.values(L).map(x => x.el)), G = [];
  const up = h('p.sub', {}, '\u00a0'), list = h('div.rows'), dr = h('div'), pr = h('div');
  const title = head('Tổng quan'); title.firstChild.append(up);
  page.append(title, lanes,
    h('div.cols', {}, h('div', {}, h('h2', {}, 'Cần chú ý'), list), h('div', {}, h('h2', {}, 'Dung lượng'), dr), h('div', {}, h('div.head.tight', {}, h('h2', {}, 'Dùng nhiều nhất lúc này'), btn('Xem chi tiết', () => go('memory'), '.small')), pr)));

  let miss = 0;
  const alive = () => list.isConnected;
  every(1000, async () => {
    let d; try { d = await api('live'); miss = 0; } catch (e) { if (++miss === 4) up.textContent = 'Không đọc được số đo trực tiếp: ' + e.message; return; }
    const m = Math.floor(Date.now() / 1000 - d.boot) / 60, dd = Math.floor(m / 1440), hh = Math.floor(m / 60) % 24;
    up.textContent = `Máy đã chạy ${dd ? dd + ' ngày ' : ''}${hh} giờ ${Math.floor(m % 60)} phút`;
    const s = d.samples, z = s.at(-1); if (!z) return;
    L.cpu.draw(s, 100, nf(z.cpu), '%', d.cores + ' luồng', p => p.cpu);
    L.ram.draw(s, 100, nf(z.ram), '%', `${size(z.used)} / ${size(z.total)}`, p => p.ram);
    (d.gpus || []).slice(0, 3).forEach((g, i) => {
      if (!G[i]) { G[i] = lane(d.gpus.length > 1 ? 'GPU ' + (i + 1) : 'GPU'); L.disk.el.before(G[i].el); }
      G[i].el.title = g.name;
      G[i].draw(s, 100, nf(s.at(-1).gpu?.[i] ?? g.load), '%', gpuLine(g), p => p.gpu?.[i] ?? 0);
    });
    const mx = (a, b, lo) => Math.max(lo, ...s.map(p => Math.max(p[a], p[b])));
    let [v, u] = split(z.read + z.write);
    L.disk.draw(s, mx('read', 'write', 5 << 20), v, u + '/s', `Đọc ${size(z.read)}, ghi ${size(z.write)}`, p => p.read, p => p.write);
    [v, u] = split(z.down + z.up);
    L.net.draw(s, mx('down', 'up', 1 << 20), v, u + '/s', `Tải ${size(z.down)}, gửi ${size(z.up)}`, p => p.down, p => p.up);
  });
  every(3000, async () => {
    let p; try { p = await api('procs'); } catch { return; }
    p.sort((a, b) => b.cpu * 4e7 + b.ram - a.cpu * 4e7 - a.ram);
    pr.replaceChildren(h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Ứng dụng'), h('th.r', {}, 'CPU'), h('th.r', {}, 'RAM'))),
      h('tbody', {}, p.slice(0, 7).map(x => h('tr', {}, h('td', {}, x.name.replace(/\.exe$/i, ''), x.count > 1 ? h('span.mute', {}, ` (${x.count})`) : null),
        h('td.r.num', {}, nf(x.cpu, 1) + '%'), h('td.r.num.nw', {}, size(x.ram)))))));
  });
  load('drives', true).then(ds => dr.replaceChildren(...ds.map(d => h('div.drive', {}, h('div', {}, h('strong', {}, driveName(d)), d.cloud ? h('span.mute', {}, ' ổ trên mây') : null), driveBar(d),
    h('div.mute', {}, `Còn trống ${size(d.free)} trong ${size(d.total)}`))))).catch(e => dr.append(empty(e.message)));

  // Từng phép kiểm tra tự hiện kết quả ngay khi xong, không chờ nhau.
  let left = attention.length, found = 0;
  const wait = h('div.empty', {}, 'Đang kiểm tra máy'); list.append(wait);
  for (const f of attention) f().catch(() => []).then(items => {
    if (!alive()) return;
    for (const i of items) {
      found++;
      const row = h('div.row', {}, h('div.mark.' + i.lv), h('div.g', {}, h('div.t', {}, i.t), h('div.d', {}, i.d)), i.go && btn(i.go[0], i.go[1], '.small'));
      i.lv === 'bad' ? list.prepend(row) : list.insertBefore(row, wait);
    }
    if (--left === 0) found ? wait.remove() : wait.textContent = 'Không có gì cần xử lý. Máy đang ổn.';
  });
}

// ---------- Sức khỏe phần cứng ----------
// Mỗi kết luận phải dựa trên dấu vết thật: cảm biến hoặc nhật ký sự cố 30 ngày.
// Không có dữ liệu thì ghi "không đo được", không đoán là tốt.
async function healthRows() {
  const get = (n, f) => load(n, f).catch(() => null);
  const [ev, hw, disks, live, sens] = await Promise.all([get('health'), get('hardware'), get('disks'), api('live').catch(() => null), get('sensors', true)]);
  const S1 = sens?.sensors || [], of = (kind, re) => S1.filter(x => x.kind === kind && re.test(x.name + ' ' + x.device));
  const top = l => l.length ? Math.max(...l.map(x => x.value)) : null, n = k => ev?.[k]?.n || 0;
  const times = k => `${n(k)} lần trong 30 ngày, gần nhất ${date(ev[k].last)}`;
  const out = [], row = (id, name, checks, ok, none) => { // checks: [mức, lý do] theo thứ tự nặng trước
    const hit = checks.filter(Boolean), bad = hit.find(c => c[0] === 'bad'), first = bad || hit[0];
    out.push({id, name, lv: first ? first[0] : ok ? 'ok' : 'none', state: first ? bad ? 'có dấu hiệu hỏng' : 'cần để ý' : ok ? 'bình thường' : 'không đo được', why: (t => t && t[0].toUpperCase() + t.slice(1))(first ? hit.map(c => c[1]).join('. ') : ok || none)}); };
  const log = 'không có lỗi nào trong nhật ký 30 ngày';
  const cpuT = top(of('temp', /cpu|ryzen|core i|core ultra|xeon|threadripper/i).filter(x => !/distance|gpu/i.test(x.name)));
  row('cpu', 'CPU', [cpuT >= 95 && ['bad', `Đang nóng ${nf(cpuT)} °C`], cpuT >= 85 && cpuT < 95 && ['warn', `Đang nóng ${nf(cpuT)} °C`], n('wheaCpu') && ['bad', `Lỗi phần cứng CPU ${times('wheaCpu')}`],
    n('throttle') && ['warn', `Bị giảm tốc độ ${times('throttle')}, thường do nóng hoặc nguồn yếu`]], ev && [cpuT && nf(cpuT) + ' °C', log].filter(Boolean).join(', '), 'Không đọc được nhật ký hệ thống');
  for (const [i, g] of (live?.gpus || []).entries()) { const hotAt = g.tempWarn || 85;
    row('gpu' + i, 'GPU ' + g.name, [g.temp >= hotAt + 8 && ['bad', `Đang nóng ${nf(g.temp)} °C`], g.temp >= hotAt && g.temp < hotAt + 8 && ['warn', `Đang nóng ${nf(g.temp)} °C`], i === 0 && n('gpuReset') && ['warn', `Driver đồ họa phải khởi động lại ${times('gpuReset')}`]],
      ev && [g.temp && nf(g.temp) + ' °C', g.watt && nf(g.watt) + ' W', log].filter(Boolean).join(', '), 'Driver không báo nhiệt độ'); }
  row('ram', 'RAM', [n('wheaRam') && ['bad', `Lỗi bộ nhớ ${times('wheaRam')}`], n('memBad') && ['bad', `Bài kiểm tra RAM phát hiện lỗi ngày ${date(ev.memBad.last)}`]],
    n('memOk') ? `Bài kiểm tra RAM ngày ${date(ev.memOk.last)} không thấy lỗi` : ev && log[0].toUpperCase() + log.slice(1) + '. Muốn chắc chắn, hãy chạy bài kiểm tra RAM', 'Không đọc được nhật ký hệ thống');
  const rails = of('volt', /^\+?(12|5|3\.3|3v3|vcc3)/i).map(x => [x, /^\+?12/.test(x.name) ? 12 : /^\+?5/.test(x.name) ? 5 : 3.3]).filter(([x, v]) => x.value > v * .5 && x.value < v * 1.5), off = rails.filter(([x, v]) => Math.abs(x.value / v - 1) > .05);
  row('psu', 'Nguồn (PSU)', [...off.map(([x, v]) => ['warn', `Đường ${x.name} đo được ${nf(x.value, 2)} V, lệch quá 5%`]), n('powerLoss') && ['warn', `Máy tắt đột ngột ${times('powerLoss')}. Có thể do nguồn, mất điện hoặc giữ nút nguồn`]],
    rails.length ? rails.map(([x]) => `${x.name} ${nf(x.value, 2)} V`).join(', ') : ev && 'Không có lần tắt đột ngột nào trong 30 ngày. Nguồn máy tính không tự báo tình trạng nên chỉ suy ra gián tiếp', 'Không đọc được nhật ký hệ thống');
  const fans = S1.filter(x => x.kind === 'fan'), spin = fans.filter(x => x.value > 0), gf = (live?.gpus || []).filter(g => g.fan || g.fanPct >= 0);
  row('fan', 'Quạt', [fans.length && !spin.length && !gf.some(g => g.fan) && ['warn', 'Không quạt nào quay. Có thể đang ở chế độ im lặng, hãy kiểm tra nếu máy nóng']],
    [...spin.map(x => `${x.name} ${nf(x.value)} vòng/phút`), ...gf.map(g => 'Quạt GPU ' + (g.fan ? nf(g.fan) + ' vòng/phút' : g.fanPct + '%'))].join(', '), 'Windows không cho đọc quạt trên bo mạch chủ. Xem hướng dẫn bên dưới');
  const zone = Math.max(...(ev?.zones || []).map(z => z.temp).filter(t => t > 15 && t < 120));
  row('board', 'Bo mạch chủ', [n('wheaPcie') && ['warn', `Lỗi đường truyền PCIe ${times('wheaPcie')}`], n('wheaOther') && ['warn', `Lỗi phần cứng khác ${times('wheaOther')}`]], ev && [zone > 0 && `Vùng nhiệt ${nf(zone)} °C`, log].filter(Boolean).join(', '), 'Không đọc được nhật ký hệ thống');
  for (const d of disks || []) row('disk', 'Ổ cứng ' + diskName(d), [d.smart && d.smart.health !== 'good' && [d.smart.health, d.smart.reasons.join('. ')], hot(d) && ['warn', `Đang nóng ${d.smart.temp} °C`]],
    d.smart && [d.smart.life >= 0 && `Còn ${d.smart.life}% tuổi thọ`, d.smart.temp > -200 && d.smart.temp + ' °C'].filter(Boolean).join(', '), d.why);
  if (n('disk')) row('diskio', 'Kết nối ổ cứng', [['warn', `Lỗi đọc ghi ${times('disk')}. Kiểm tra cáp hoặc sao lưu dữ liệu`]]);
  const w = wearOf(hw?.battery); if (hw?.battery) row('battery', 'Pin', [w >= 40 && ['bad', `Đã chai ${w}%`], w >= 25 && w < 40 && ['warn', `Đã chai ${w}%`]], w != null && `Còn ${100 - w}% dung lượng`, 'Pin không báo dung lượng thiết kế');
  if (n('bluescreen')) row('bsod', 'Màn hình xanh', [['warn', `${times('bluescreen')}. Thường do driver, đôi khi do RAM hoặc ổ cứng`]]);
  return out;
}

const SENSOR = {temp: ['Nhiệt độ', v => nf(v, 1) + ' °C'], fan: ['Quạt', v => nf(v) + ' vòng/phút'], volt: ['Điện áp', v => nf(v, 3) + ' V'], power: ['Công suất', v => nf(v, 1) + ' W']};
async function sensorBox() {
  const [d, ev, live] = await Promise.all([load('sensors', true), load('health').catch(() => null), api('live')]);
  const list = d.sensors.filter(x => SENSOR[x.kind]), out = h('div');
  for (const g of live.gpus || []) { if (g.temp) list.push({device: g.name, name: 'GPU', kind: 'temp', value: g.temp}); if (g.fan) list.push({device: g.name, name: 'Quạt GPU', kind: 'fan', value: g.fan}); if (g.watt) list.push({device: g.name, name: 'GPU', kind: 'power', value: g.watt}); }
  if (!d.source) out.append(h('div.note.info', {}, h('span', {}, 'Để xem quạt, nhiệt độ CPU và điện áp nguồn, máy cần một driver đọc cảm biến mà WinCare không tự cài. Hãy cài LibreHardwareMonitor (miễn phí, mã nguồn mở), chạy bằng quyền quản trị rồi bật Options, Remote Web Server, Run. WinCare sẽ tự nhận số liệu.'),
    btn('Trang tải', () => api('settings', {id: 'lhm'}))));
  for (const [k, [title, f]] of Object.entries(SENSOR)) { const l = list.filter(x => x.kind === k); if (l.length) out.append(h('h3', {}, title), h('table', {}, h('tbody', {}, l.map(x => h('tr', {}, h('td', {}, x.name), h('td.mute', {}, x.device), h('td.r.num.nw', {}, f(x.value))))))); }
  const lights = [].concat(ev?.lights || []);
  out.append(h('h3', {}, 'Đèn và màn hình'), h('div.rows', {},
    h('div.row', {}, h('div.g', {}, h('div.t', {}, 'Đèn LED'), h('div.d', {}, lights.length ? lights.join(', ') : 'Không có thiết bị nào hỗ trợ Dynamic Lighting của Windows. Đèn RGB dùng phần mềm riêng của hãng thì Windows không nhìn thấy')), btn('Mở cài đặt đèn', () => api('settings', {id: 'lights'}), '.small')),
    h('div.row', {}, h('div.g', {}, h('div.t', {}, 'Độ sáng màn hình'), h('div.d', {}, ev?.bright != null ? ev.bright + '%' : 'Màn hình rời không báo độ sáng cho Windows')), btn('Mở cài đặt màn hình', () => api('settings', {id: 'display'}), '.small'))));
  return out;
}

// ---------- Trang: Phần cứng ----------
async function hardwarePage(page) {
  const box = h('div', {}, empty('Đang đọc thông tin phần cứng, mất vài giây'));
  const draw = async fresh => {
    if (fresh) { box.replaceChildren(empty('Đang đọc lại')); await api('hardware?refresh').then(d => cache.hardware = Promise.resolve(d)); }
    const d = await load('hardware'), a = x => x || [];
    const sp = (k, ...v) => [h('dt', {}, k), h('dd', {}, ...v)];
    const ram = a(d.ram).reduce((s, r) => s + Number(r.bytes), 0), b = d.battery, w = wearOf(b);
    box.replaceChildren(
      h('h2', {}, 'Cấu hình'),
      h('dl.specs', {}, sp('Máy', [d.system.maker, d.system.model].filter(Boolean).join(' ') || '–'), sp('Windows', `${d.system.os || '–'} (bản dựng ${d.system.build || '–'})`),
        a(d.cpu).map(c => sp('CPU', `${(c.name || '').trim()}, ${c.cores} nhân, ${c.threads} luồng`)),
        a(d.gpu).map(g => sp('Đồ họa', g.name, h('div.mute', {}, `Driver ${g.driver || '–'}${g.date ? ', phát hành ' + date(g.date) : ''}`))),
        sp('RAM', ram ? size(ram) : '–', a(d.ram).map(r => h('div.mute', {}, `${r.slot || 'Khe'}: ${size(r.bytes)}${r.mhz ? ', ' + r.mhz + ' MHz' : ''}${r.part ? ', ' + r.part : ''}`))),
        sp('Bo mạch chủ', [d.board.maker, d.board.model].filter(Boolean).join(' ') || '–', h('div.mute', {}, `BIOS ${d.board.bios || '–'}${d.board.biosDate ? ', ' + date(d.board.biosDate) : ''}`)),
        b && sp('Pin', w == null ? 'Không đọc được dung lượng thiết kế' : `Còn ${100 - w}% dung lượng so với lúc mới`, b.cycles ? h('div.mute', {}, `${b.cycles} chu kỳ sạc`) : null)),
      h('h2', {}, 'Thiết bị và driver'),
      problems(d).length ? h('div.rows', {}, problems(d).map(p => h('div.row', {}, h('div.mark.warn'), h('div.g', {}, h('div.t', {}, p.name), h('div.d', {}, 'Thiết bị ' + (PNP[p.code] || 'gặp lỗi mã ' + p.code))))))
        : empty('Mọi thiết bị đều có driver và hoạt động bình thường.'),
      btn('Mở Device Manager', () => api('settings', {id: 'devices'})));
  };
  const hbox = h('div', {}, empty('Đang đọc cảm biến và nhật ký sự cố')), sbox = h('div');
  const WORD = {ok: 'Bình thường', warn: 'Cần để ý', bad: 'Có dấu hiệu hỏng', none: 'Không đo được'};
  const health = async () => {
    const rows = await healthRows(); if (!page.isConnected) return;
    hbox.replaceChildren(h('div.rows.multi', {}, rows.map(x => h('div.row', {}, h('div.mark.' + x.lv), h('div.g', {}, h('div.t', {}, x.name), h('div.d', {}, x.why)), x.id === 'ram' ? btn('Kiểm tra RAM', () => api('settings', {id: 'memtest'}), '.small') : null, h('strong.verdict.' + x.lv, {}, WORD[x.lv])))));
  };
  const sensors = async () => { const b = await sensorBox(); if (page.isConnected) sbox.replaceChildren(b); };
  const fail = b => e => b.replaceChildren(empty(e.message));
  page.append(head('Phần cứng', 'Kết luận dựa trên cảm biến và nhật ký sự cố của Windows trong 30 ngày.', btn('Đọc lại', async () => { delete cache.health; delete cache.disks; await Promise.all([draw(true), health(), sensors()]); })),
    h('h2', {}, 'Sức khỏe'), hbox, h('div.panels', {}, h('section', {}, h('h2', {}, 'Cảm biến'), sbox), box));
  health().catch(fail(hbox)); sensors().catch(fail(sbox));
  S.timers.push(setInterval(() => { if (!document.hidden) sensors().catch(() => {}); }, 5000));
  await draw().catch(e => box.replaceChildren(empty('Không đọc được phần cứng: ' + e.message)));
}

// ---------- Trang: Dọn dẹp ----------
async function scan(c) {
  if (S.scans[c.id]) return S.scans[c.id];
  try { return S.scans[c.id] = await api('scan?id=' + c.id); } catch { return null; }
}
async function cleanPage(page) {
  page.append(...await cleaner('', 'Dọn dẹp', 'Chọn hạng mục, xem danh sách từng file rồi mới duyệt xóa. Đóng trình duyệt trước để dọn được nhiều hơn.'));
}
// cleaner dựng danh sách hạng mục của một nhóm: '' là dọn dẹp chung, 'dev' là lập trình.
async function cleaner(group, title, sub) {
  const cats = (await load('clean')).filter(c => c.group === group), key = group || 'main', out = [];
  const locked = c => c.admin && !S.info.admin;
  const picked = (S.pickedIn ??= {})[key] ??= new Set(cats.filter(c => c.default && !locked(c)).map(c => c.id));
  const total = h('div.total', {}, '0 B'), rows = h('div.rows.multi'), cells = {};
  const sum = () => { total.textContent = size([...picked].reduce((a, id) => a + (S.scans[id]?.bytes || 0), 0)); goBtn.disabled = !picked.size; };
  const cell = c => { const s = S.scans[c.id]; cells[c.id].textContent = s ? s.bytes ? size(s.bytes) : locked(c) ? '–' : 'Trống' : 'Đang quét'; };
  const scanAll = () => Promise.all(cats.map(async c => { cell(c); await scan(c); cell(c); sum(); }));
  const result = h('div');
  const goBtn = btn('Xem danh sách để duyệt', async () => {
    const pick = cats.filter(c => picked.has(c.id));
    const r = await review({kind: 'clean', ids: pick.map(c => c.id)}, 'Duyệt danh sách sẽ xóa');
    if (!r) return;
    toast(`Đã xóa ${nf(r.files)} file, ${nf(r.dirs)} thư mục, giải phóng ${size(r.bytes)}`);
    result.replaceChildren(r.skipped ? h('details', {}, h('summary', {}, `${nf(r.skipped)} mục đã duyệt nhưng không xóa được`),
      h('div.rows', {}, r.skips.map(k => h('div.row', {}, h('div.g', {}, h('div.d', {}, k.path)), h('span.mute.nw', {}, k.reason))))) : '');
    for (const c of pick) delete S.scans[c.id];
    await scanAll();
  }, '.primary');
  const again = btn('Quét lại', async () => { for (const c of cats) delete S.scans[c.id]; await scanAll(); });
  out.push(group ? h('div.head.tight', {}, h('h2', {}, title), h('div.acts', {}, again, goBtn)) : head(title, sub, again, goBtn), group ? h('p.mute', {}, sub) : null,
    h('div', {}, total, h('div.mute', {}, 'trong các mục đã chọn')), result, h('br'),
    cats.some(c => c.admin) ? adminNote('Một số mục của Windows cần quyền quản trị để dọn.') : null, rows);
  for (const c of cats) {
    cells[c.id] = h('span.num.nw');
    const box = h('input', {type: 'checkbox', id: 'c-' + c.id, checked: picked.has(c.id), disabled: locked(c), onchange: e => { e.target.checked ? picked.add(c.id) : picked.delete(c.id); sum(); }});
    rows.append(h('div.row' + (locked(c) ? '.off' : ''), {}, box, h('label.g', {for: 'c-' + c.id}, h('div.t', {}, c.name), h('div.d', {}, c.desc + (locked(c) ? '. Cần quyền quản trị' : ''))), cells[c.id]));
  }
  sum(); scanAll();
  return out.filter(Boolean);
}

// ---------- Trang: Dung lượng ----------
const SVGNS = 'http://www.w3.org/2000/svg';
const svgEl = (tag, attrs) => { const e = document.createElementNS(SVGNS, tag); for (const [k, v] of Object.entries(attrs)) e.setAttribute(k, v); return e; };
const parentOf = (p, root) => { if (p.length <= root.length) return null; const u = p.replace(/\\[^\\]+\\?$/, ''); return u.length < 3 ? u + '\\' : u; };
// 8 màu cố định cho 8 mục lớn nhất, phần còn lại màu xám. Không tái sử dụng màu.
const hue = (k, i) => k.path && i < 8 ? `var(--s${i + 1})` : 'var(--rest)';

// Biểu đồ vòng nhiều lớp: vòng trong là mục con trực tiếp, càng ra ngoài càng sâu.
function sunburst(view, isRoot, open, up) {
  const R0 = 78, W = 29, svg = svgEl('svg', {viewBox: '-228 -228 456 456', class: 'burst', role: 'img', 'aria-label': 'Biểu đồ dung lượng, số liệu có trong danh sách bên cạnh'});
  const label = h('div.hub'), wrap = h('div.burstwrap', {}, svg, label);
  const info = n => label.replaceChildren(h('b.num', {}, size(n.bytes)), h('span', {}, n.name), n === view ? h('small', {}, isRoot ? 'Bấm vào lát để mở' : 'Bấm vào giữa để lùi') : h('small', {}, nf(n.bytes / (view.bytes || 1) * 100, 1) + '%'));
  const pt = (r, a) => `${(r * Math.sin(a)).toFixed(2)} ${(-r * Math.cos(a)).toFixed(2)}`;
  const arc = (r, a, b) => { // vòng tròn kín phải vẽ bằng hai cung
    b = Math.min(b, a + Math.PI * 2 - 1e-4); const o = r + W, L = b - a > Math.PI ? 1 : 0;
    return `M${pt(r, a)}A${r} ${r} 0 ${L} 1 ${pt(r, b)}L${pt(o, b)}A${o} ${o} 0 ${L} 0 ${pt(o, a)}Z`; };
  const draw = (n, depth, a, b, color) => {
    let x = a; const total = n.bytes || 1;
    (n.kids || []).forEach((k, i) => {
      const y = x + (b - a) * k.bytes / total, c = depth ? (k.path ? color : 'var(--rest)') : hue(k, i);
      if (y - x > .006) {
        const p = svgEl('path', {d: arc(R0 + depth * W, x, y), fill: c, 'fill-opacity': [1, .8, .62, .47, .35][depth]});
        p.addEventListener('pointerenter', () => { info(k); p.classList.add('on'); });
        p.addEventListener('pointerleave', () => { info(view); p.classList.remove('on'); });
        if (k.dir) { p.classList.add('go'); p.addEventListener('click', () => open(k.path)); }
        svg.append(p);
        draw(k, depth + 1, x, y, c);
      }
      x = y;
    });
  };
  draw(view, 0, 0, Math.PI * 2);
  const hub = svgEl('circle', {r: R0 - 3, class: isRoot ? 'hubc' : 'hubc go'}); if (!isRoot) hub.addEventListener('click', up);
  svg.append(hub); info(view);
  return wrap;
}

async function spacePage(page) {
  const ds = await load('drives', true), out = h('div'), bar = h('div.collect'), input = h('input', {type: 'text', 'aria-label': 'Thư mục cần phân tích', placeholder: 'C:\\Users', spellcheck: 'false'});
  S.picks ??= new Map();
  let timer, tab = 'tree', data;
  const covers = p => { for (const k of S.picks.keys()) if (p === k || p.startsWith(k.replace(/\\?$/, '\\'))) return k; return null; };
  const start = async p => { clearTimeout(dupTimer); tab = 'tree'; input.value = p; S.path = p; S.at = null; S.picks.clear(); paintBar(); await api('analyze', {path: p}); await poll(); };
  const poll = async () => {
    clearTimeout(timer);
    if (!page.isConnected) return;
    const s = await api('analyze');
    if (s.running) {
      out.replaceChildren(h('div.total', {}, size(s.bytes)), h('p.mute', {}, `Đang quét ${s.path}, đã đọc ${nf(s.files)} file`), h('br'), btn('Dừng', () => api('stop', {})));
      timer = setTimeout(() => poll().catch(e => toast(e.message, true)), 250);
    } else if (s.error) out.replaceChildren(empty(s.error));
    else if (s.ready) await open(S.at);
    else out.replaceChildren(tabsBar(), empty('Chọn một ổ đĩa để bắt đầu quét.'));
  };
  const open = async p => {
    let d; try { d = await api('tree' + (p ? '?path=' + encodeURIComponent(p) : '')); } catch (e) { if (!p) throw e; return open(null); }
    data = d; S.at = d.view.path; S.path = d.root; input.value ||= d.root; show();
  };
  const pick = (k, on) => {
    if (on) { for (const q of [...S.picks.keys()]) if (q.startsWith(k.path.replace(/\\?$/, '\\'))) S.picks.delete(q); S.picks.set(k.path, k.bytes); } else S.picks.delete(k.path);
    show(); };
  const check = k => { const by = covers(k.path); return h('input', {type: 'checkbox', checked: !!by, disabled: !!by && by !== k.path, 'aria-label': 'Chọn để xóa ' + k.path, onchange: e => pick(k, e.target.checked)}); };
  const reveal = p => btn('Mở vị trí', () => api('open', {path: p}), '.small');
  const show = () => {
    const v = data.view, root = data.root, up = parentOf(v.path, root), nav = p => open(p).catch(e => toast(e.message, true)), scroll = main.scrollTop;
    const crumbs = []; for (let p = v.path; p; p = parentOf(p, root)) crumbs.unshift(p);
    const kids = v.kids || [];
    out.replaceChildren(
      h('div.crumbs', {}, crumbs.map((p, i) => [i ? h('span.mute', {}, '\\') : null, i === crumbs.length - 1 ? h('strong', {}, i ? p.split('\\').pop() : p) : h('button.linky', {type: 'button', onclick: () => nav(p)}, i ? p.split('\\').pop() : p)]),
        h('span.mute.end', {}, `Quét mất ${nf(data.millis / 1000, 1)} giây` + (data.errors ? `, ${nf(data.errors)} thư mục không đủ quyền đọc` : ''))),
      tabsBar(),
      tab === 'tree' ? h('div.map', {}, sunburst(v, !up, nav, () => nav(up)),
        kids.length ? h('div.multi', {}, h('table', {}, h('tbody', {}, kids.map((k, i) => h('tr', {}, h('td.tick', {}, k.path ? check(k) : ''), h('td.tick', {}, h('i.sw', {style: 'background:' + hue(k, i)})),
          h('td', {}, k.dir ? h('button.linky', {type: 'button', onclick: () => nav(k.path)}, k.name) : k.name, k.files > 1 ? h('span.mute.cnt', {}, nf(k.files) + ' file') : null),
          h('td.r.num.nw.mute', {}, nf(k.bytes / (v.bytes || 1) * 100, 1) + '%'), h('td.r.num.nw', {}, size(k.bytes)), h('td.r', {}, k.path ? reveal(k.path) : '')))))) : empty('Thư mục này trống.'))
      : h('div.multi', {}, h('table', {}, h('tbody', {}, data.largest.map(f => h('tr', {}, h('td.tick', {}, check(f)), h('td', {}, h('strong', {}, f.name), h('div.d', {}, f.path.slice(0, -f.name.length - 1))), h('td.nw.mute', {}, 'Sửa ' + date(f.mtime)), h('td.r.num.nw', {}, size(f.bytes)), h('td.r.nw', {}, reveal(f.path))))))));
    main.scrollTop = scroll; paintBar();
  };
  // ----- File trùng lặp -----
  S.dups ??= new Set();
  let dupTimer, dupData;
  const tabsBar = () => h('div.tabs', {}, [['tree', 'Theo thư mục'], ['big', 'File lớn nhất'], ['dup', 'File trùng lặp']].map(([id, l]) => h('button', {type: 'button', 'aria-pressed': String(tab === id), onclick: () => {
    if (id === tab) return; if (id === 'dup') return showDupes(); tab = id; clearTimeout(dupTimer); paintBar(); data ? show() : poll().catch(e => toast(e.message, true)); }}, l)));
  const least = h('select', {'aria-label': 'Bỏ qua file nhỏ hơn'}, [[102400, '100 KB'], [1048576, '1 MB'], [10485760, '10 MB'], [104857600, '100 MB']].map(([v, l]) => h('option', {value: v, selected: v === 1048576}, 'File từ ' + l)));
  const findBtn = btn('Tìm file trùng', async () => { S.dups.clear(); const p = input.value || S.path || 'C:\\'; input.value = p; await api('dupes', {path: p, least: Number(least.value)}); await showDupes(); }, '.primary');
  const showDupes = async () => {
    clearTimeout(dupTimer); clearTimeout(timer); tab = 'dup'; paintBar();
    const d = await api('dupes'); if (!page.isConnected || tab !== 'dup') return;
    const tools = h('div.filters.dup', {}, h('span.mute', {}, 'So nội dung từng byte trong ổ hoặc thư mục ghi ở ô phía trên.'), least, findBtn);
    if (d.running) {
      out.replaceChildren(tabsBar(), h('div.total', {}, d.todo ? nf(Math.min(100, d.done / d.todo * 100)) + '%' : nf(d.found) + ' file'), h('p.mute', {}, d.todo ? `Đang so nội dung trong ${d.path}, đã đọc ${size(d.done)} trên ${size(d.todo)}` : `Đang liệt kê file trong ${d.path}`), h('br'), btn('Dừng', () => api('dupstop', {})));
      dupTimer = setTimeout(() => showDupes().catch(e => toast(e.message, true)), 400); return;
    }
    dupData = d;
    if (!d.ready) return out.replaceChildren(tabsBar(), tools, empty(d.error || 'Chưa tìm. Bỏ qua Windows, Program Files và file OneDrive chỉ nằm trên mây.'));
    drawDupes(tools);
  };
  const folder = p => p.slice(0, p.lastIndexOf('\\')), base = p => p.slice(p.lastIndexOf('\\') + 1);
  // Luôn chừa ít nhất một bản trong mỗi nhóm; máy chủ cũng kiểm tra lại điều này.
  const auto = rule => { S.dups.clear(); for (const g of dupData.groups) { const keep = g.files.reduce((a, f) => rule(f, a) ? f : a); for (const f of g.files) if (f !== keep) S.dups.add(f.path); } };
  const drawDupes = tools => {
    const y = main.scrollTop, d = dupData;
    out.replaceChildren(tabsBar(), tools, d.groups.length ? h('div', {}, h('div.total', {}, size(d.waste)), h('p.mute', {}, `có thể lấy lại từ ${nf(d.count)} nhóm trùng trong ${d.path}` + (d.count > d.groups.length ? `. Đang hiện ${d.groups.length} nhóm lớn nhất` : '')),
      h('div.filters.dup', {}, h('span', {}, 'Chọn nhanh, mỗi nhóm giữ lại:'), [['Bản cũ nhất', (a, b) => a.mtime < b.mtime], ['Bản mới nhất', (a, b) => a.mtime > b.mtime], ['Đường dẫn ngắn nhất', (a, b) => a.path.length < b.path.length]].map(([l, f]) => btn(l, () => { auto(f); drawDupes(tools); }, '.small')), btn('Bỏ chọn hết', () => { S.dups.clear(); drawDupes(tools); }, '.small')),
      h('div.multi', {}, d.groups.map(g => { const left = g.files.filter(f => !S.dups.has(f.path)).length;
        return h('div.dupg', {}, h('div.dh', {}, h('strong', {}, base(g.files[0].path)), h('span.mute', {}, `${g.files.length} bản, mỗi bản ${size(g.size)}`)),
          g.files.map(f => { const on = S.dups.has(f.path); return h('label' + (on ? '.out' : ''), {}, h('input', {type: 'checkbox', checked: on, disabled: !on && left === 1, 'aria-label': 'Xóa ' + f.path, onchange: e => { e.target.checked ? S.dups.add(f.path) : S.dups.delete(f.path); drawDupes(tools); }}),
            h('span.g', {}, folder(f.path), base(f.path) !== base(g.files[0].path) ? h('span.mute', {}, ' (' + base(f.path) + ')') : null), h('span.mute.nw', {}, on ? 'sẽ xóa' : left === 1 ? 'giữ lại' : '', ' ', date(f.mtime)), btn('Mở vị trí', () => api('open', {path: f.path}), '.small')); })); }))) : empty('Không có file trùng lặp nào.'));
    main.scrollTop = y; paintBar();
  };
  const mode = h('select', {'aria-label': 'Cách xóa', onchange: () => S.nuke = mode.value === 'nuke'}, h('option', {value: 'bin'}, 'Chuyển vào thùng rác'), h('option', {value: 'nuke'}, 'Xóa hẳn'));
  mode.value = S.nuke ? 'nuke' : 'bin';
  const goBtn = btn('Xem danh sách để duyệt', async () => {
    const recycle = mode.value === 'bin', dups = tab === 'dup';
    const r = await review({kind: dups ? 'dupes' : 'delete', ids: dups ? [...S.dups] : [...S.picks.keys()], recycle}, recycle ? 'Duyệt danh sách chuyển vào thùng rác' : 'Duyệt danh sách xóa hẳn');
    if (!r) return;
    toast(`${recycle ? 'Đã chuyển vào thùng rác' : 'Đã xóa'} ${nf(r.files)} file, ${nf(r.dirs)} thư mục (${size(r.bytes)})`);
    if (r.skipped) toast(`${nf(r.skipped)} mục không xóa được. ${r.skips.slice(0, 3).map(k => `${k.path}: ${k.reason}`).join('\n')}`, true);
    const at = S.at; delete S.scans.recycle; delete cache.drives; S.picks.clear();
    if (dups) { S.dups.clear(); await api('dupes', {path: dupData.path, least: Number(least.value)}); return showDupes(); }
    paintBar();
    await api('analyze', {path: S.path}); S.at = at; await poll();
  }, '.primary');
  const clear = btn('Bỏ chọn hết', () => { if (tab === 'dup') { S.dups.clear(); return showDupes(); } S.picks.clear(); show(); }), sum = h('span');
  bar.append(sum, clear, mode, goBtn);
const paintBar = () => {
    const dups = tab === 'dup', n = dups ? S.dups.size : S.picks.size;
    const bytes = dups ? (dupData?.groups || []).reduce((a, g) => a + g.size * g.files.filter(f => S.dups.has(f.path)).length, 0) : [...S.picks.values()].reduce((a, b) => a + b, 0);
    bar.hidden = !n; sum.textContent = `Đã chọn ${nf(n)} mục, ${size(bytes)}`;
  };
  const scanBtn = btn('Quét', () => start(input.value), '.primary');
  input.addEventListener('keydown', e => e.key === 'Enter' && scanBtn.click());
  page.append(head('Dung lượng', 'Xem thứ gì chiếm chỗ và tìm file trùng lặp. Đánh dấu thứ muốn xóa, xem danh sách rồi mới duyệt.'),
    h('div.filters', {}, ds.map(d => btn(`${driveName(d)}, trống ${size(d.free)}`, () => start(d.path))), input, scanBtn), out, bar);
  paintBar();
  if (S.path && !S.at) await start(S.path); else { input.value = S.path || ''; await poll(); }
}

// ---------- Trang: Ổ cứng (S.M.A.R.T.) ----------
function tempChart(points) {
  if (points.length < 2) return h('p.mute', {}, 'Biểu đồ nhiệt độ hiện ra sau lần đo thứ hai. Trang này tự đo lại mỗi phút khi đang mở.');
  const W = 600, H = 96, cs = points.map(p => p.c), lo = Math.min(...cs) - 2, hi = Math.max(...cs) + 2, t0 = points[0].t, span = points.at(-1).t - t0 || 1;
  const X = p => (p.t - t0) / span * W, Y = p => H - (p.c - lo) / (hi - lo) * H, clock = t => new Date(t).toLocaleTimeString('vi-VN', {hour: '2-digit', minute: '2-digit'});
  const svg = svgEl('svg', {viewBox: `0 0 ${W} ${H}`, preserveAspectRatio: 'none', class: 'temps', role: 'img', 'aria-label': 'Nhiệt độ theo thời gian'});
  const cur = svgEl('line', {y1: 0, y2: H, class: 'cursor', x1: -9, x2: -9});
  svg.append(svgEl('path', {d: points.map((p, i) => (i ? 'L' : 'M') + X(p).toFixed(1) + ' ' + Y(p).toFixed(1)).join(''), class: 'l1'}), cur);
  const idle = `Thấp nhất ${Math.min(...cs)} °C, cao nhất ${Math.max(...cs)} °C, từ ${clock(t0)} đến ${clock(points.at(-1).t)}`, read = h('p.mute', {}, idle);
  svg.addEventListener('pointermove', e => { const b = svg.getBoundingClientRect(), x = (e.clientX - b.left) / b.width * W, p = points.reduce((a, q) => Math.abs(X(q) - x) < Math.abs(X(a) - x) ? q : a);
    cur.setAttribute('x1', X(p)); cur.setAttribute('x2', X(p)); read.textContent = `${clock(p.t)}: ${p.c} °C`; });
  svg.addEventListener('pointerleave', () => { cur.setAttribute('x1', -9); cur.setAttribute('x2', -9); read.textContent = idle; });
  return h('div', {}, svg, read);
}

async function disksPage(page) {
  const tabs = h('div.disktabs'), body = h('div', {}, empty('Đang đọc ổ cứng'));
  let list = [], hex = false, serial = false;
  const known = v => v != null && v >= 0;
  const facts = (d, s) => [['Ký tự ổ', d.letters.join(' ') || 'Không có'], ['Dung lượng', size(d.bytes)], ['Kết nối', s?.link || d.bus],
    ['Loại', s ? s.kind === 'NVMe' || s.rpm === 1 ? 'SSD' : s.rpm > 1 ? `HDD ${nf(s.rpm)} vòng/phút` : '' : ''], ['Firmware', d.firmware],
    ['Đã hoạt động', known(s?.hours) ? `${nf(s.hours)} giờ (${nf(s.hours / 24)} ngày)` : ''], ['Số lần bật', known(s?.cycles) ? nf(s.cycles) : ''],
    ['Mất điện đột ngột', known(s?.unsafeOffs) ? nf(s.unsafeOffs) + ' lần' : ''], ['Tổng đã ghi', known(s?.written) ? size(s.written) : ''], ['Tổng đã đọc', known(s?.read) ? size(s.read) : ''],
    ['Tính năng', s?.features.join(', ')], ['Từ ' + (d.first ? date(d.first.t) : ''), s && d.first && Date.now() - d.first.t > 864e5 ? trend(d.first, s) : '']].filter(f => f[1]);
  const trend = (f, s) => [f.written >= 0 && s.written > f.written && 'ghi thêm ' + size(s.written - f.written), f.life >= 0 && s.life >= 0 && (f.life > s.life ? `tuổi thọ giảm ${f.life - s.life}%` : 'tuổi thọ không đổi'), s.bad > f.bad ? `thêm ${nf(s.bad - f.bad)} lỗi` : 'không có lỗi mới'].filter(Boolean).join(', ');
  const raw = a => hex && /^\d+$/.test(a.raw) ? BigInt(a.raw).toString(16).toUpperCase().padStart(12, '0') : /^\d+$/.test(a.raw) ? BigInt(a.raw).toLocaleString('vi-VN') : a.raw;
  const id = (a, k) => k === 'NVMe' ? String(a.id) : a.id.toString(16).toUpperCase().padStart(2, '0');
  const report = d => { const s = d.smart; return [`${d.model}`, ...facts(d, s).map(f => f.join(': ')), s && `Tình trạng: ${HEALTH[s.health]}${s.life >= 0 ? ` (còn ${s.life}%)` : ''}`, s && s.temp > -200 && `Nhiệt độ: ${s.temp} °C`, ...(s?.reasons || []), '',
    ...(s?.attrs || []).map(a => [id(a, s.kind), a.name, ...(a.current < 0 ? [] : [a.current, a.worst, a.limit]), a.raw].join('\t'))].filter(x => x !== false && x != null).join('\r\n'); };
  const draw = () => {
    if (!list.length) return body.replaceChildren(empty('Không tìm thấy ổ cứng nào.'));
    const d = list.find(x => x.num === S.disk) || list[0], s = d.smart; S.disk = d.num;
    tabs.replaceChildren(...list.map(x => h('button', {type: 'button', 'aria-pressed': String(x === d), onclick: () => { S.disk = x.num; serial = false; draw(); }},
      h('i.mark.' + (x.smart?.health || 'none')), h('span', {}, h('b', {}, x.letters.join(' ') || 'Ổ ' + x.num), h('small', {}, x.model)), x.smart?.temp > -200 ? h('span.num', {}, x.smart.temp + ' °C') : null)));
    const win = S.winHealth?.[d.num], odd = win && win !== 'Healthy';
    body.replaceChildren(
      h('div.disk', {},
        h('div.health.' + (s ? s.health : 'none'), {}, h('span', {}, 'Tình trạng'), h('b', {}, s ? HEALTH[s.health] : 'Không rõ'), s?.life >= 0 ? h('span', {}, `Còn khoảng ${s.life}% tuổi thọ ghi`) : null,
          s?.temp > -200 ? [h('span.sep', {}, 'Nhiệt độ'), h('b' + (hot(d) ? '.hot' : ''), {}, s.temp + ' °C'), s.temps?.length > 1 ? h('span', {}, 'Cảm biến: ' + s.temps.join(', ')) : null] : null),
        h('div', {}, h('h2.model', {}, d.model || 'Ổ ' + d.num),
          s?.reasons.length ? h('div.why.' + s.health, {}, s.reasons.map(x => h('div', {}, x + '.')), h('div', {}, h('strong', {}, 'Hãy sao lưu dữ liệu quan trọng trước khi làm việc khác.'))) : null,
          odd ? h('div.why.bad', {}, `Windows cũng báo ổ này có vấn đề (${win}).`) : null,
          h('dl.specs.two', {}, facts(d, s).map(([k, v]) => [h('dt', {}, k), h('dd', {}, v)]), d.serial ? [h('dt', {}, 'Số sê-ri'), h('dd', {}, serial ? d.serial : h('button.linky', {type: 'button', onclick: () => { serial = true; draw(); }}, 'Hiện'))] : null))),
      s ? '' : d.needAdmin ? adminNote(d.why + '.') : h('p.note', {}, d.why + (win ? `. Windows báo: ${win === 'Healthy' ? 'bình thường' : win}` : '') + '.'),
      h('div.panels', {}, s && s.temp > -200 ? [h('h2', {}, 'Nhiệt độ'), tempChart(d.history)].reduce((a, x) => (a.append(x), a), h('div')) : '',
      s ? h('div', {}, h('div.head.tight', {}, h('h2', {}, 'Chi tiết S.M.A.R.T.'), h('label.inline', {}, h('input', {type: 'checkbox', checked: hex, onchange: e => { hex = e.target.checked; draw(); }}), 'Giá trị gốc dạng hex')),
        h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'ID'), h('th', {}, 'Thuộc tính'), s.kind === 'ATA' ? ['Hiện tại', 'Tệ nhất', 'Ngưỡng'].map(x => h('th.r.nw', {}, x)) : null, h('th.r.nw', {}, 'Giá trị gốc'))),
          h('tbody', {}, s.attrs.map(a => h('tr', {}, h('td.num.nw', {}, id(a, s.kind)), h('td', {}, a.name, a.level ? h('strong.' + a.level, {}, ' ' + HEALTH[a.level]) : null),
            s.kind === 'ATA' ? [a.current, a.worst, a.limit].map(x => h('td.r.num', {}, x)) : null, h('td.r.num.nw', {}, raw(a)))))),
        h('p.sub', {}, 'Tình trạng dựa trên số liệu ổ tự báo, không dự đoán được chính xác lúc hỏng. Ổ báo Tốt vẫn cần sao lưu.')) : ''));
  };
  const read = async () => { list = await load('disks', true); if (page.isConnected) draw(); };
  page.append(head('Ổ cứng', null, btn('Sao chép báo cáo', async () => { const d = list.find(x => x.num === S.disk); if (d) { await navigator.clipboard.writeText(report(d)); toast('Đã sao chép, không kèm số sê-ri'); } }), btn('Đọc lại', read)), tabs, body);
  S.timers.push(setInterval(() => { if (!document.hidden) read().catch(() => {}); }, 60000));
  load('hardware').then(d => { S.winHealth = Object.fromEntries((d.disks || []).map(x => [x.num, x.health])); if (page.isConnected && list.length) draw(); }).catch(() => {});
  await read();
}

// ---------- Trang: Khởi động ----------
async function startupPage(page) {
  const rows = h('div.rows.multi'), items = await load('startup', true);
  page.append(head('Khởi động', 'Ứng dụng tự chạy khi bạn đăng nhập. Tắt ở đây giống tắt trong Task Manager, bật lại lúc nào cũng được.', btn('Mục từ Microsoft Store', () => api('settings', {id: 'startup'}))),
    items.some(i => i.scope !== 'Tài khoản của bạn') && adminNote('Mục áp dụng cho mọi tài khoản cần quyền quản trị để thay đổi.') || '', rows);
  if (!items.length) rows.append(empty('Không có ứng dụng nào tự chạy.'));
  for (const i of items) {
    const sw = h('button.switch', {type: 'button', role: 'switch', 'aria-checked': String(i.enabled), 'aria-label': i.name, onclick: () => run(sw, async () => {
      if (!await review({kind: 'startup', id: i.id, on: !i.enabled}, i.enabled ? 'Duyệt tắt mục khởi động' : 'Duyệt bật mục khởi động', i.enabled ? 'Duyệt và tắt' : 'Duyệt và bật')) return;
      i.enabled = !i.enabled; sw.setAttribute('aria-checked', String(i.enabled)); delete cache.startup;
      toast(`${i.enabled ? 'Đã bật' : 'Đã tắt'} ${i.name}`);
    })});
    rows.append(h('div.row', {}, h('div.g', {}, h('div.t', {}, i.name), h('div.d', {}, i.exe || i.command), i.missing && h('div.d.warn', {}, 'File này không còn tồn tại')), h('span.mute.nw', {}, i.scope), sw));
  }
}

// ---------- Trang: Dịch vụ ----------
const START = {auto: 'Tự động', delayed: 'Tự động, trễ', manual: 'Thủ công', disabled: 'Tắt'};
const KEEP = {must: ['Bắt buộc giữ', 'ok'], keep: ['Nên giữ', 'ok'], maybe: ['Tùy nhu cầu', 'warn'], off: ['Có thể tắt', 'warn'], app: ['Của phần mềm', 'mute'], unknown: ['Chưa đánh giá', 'mute']};
async function servicesPage(page) {
  const box = h('div'), count = h('p.mute');
  const q = h('input', {type: 'search', placeholder: 'Tìm theo tên hoặc công dụng, ví dụ: máy in', 'aria-label': 'Tìm dịch vụ', oninput: () => draw()});
  const pick = (label, opts) => h('select', {'aria-label': label, onchange: () => draw()}, opts.map(([v, l]) => h('option', {value: v}, l)));
  const fk = pick('Mức cần giữ', [['', 'Mọi mức'], ...Object.entries(KEEP).map(([k, v]) => [k, v[0]]), ['sug', 'Đang được gợi ý']]), fr = pick('Trạng thái', [['', 'Mọi trạng thái'], ['run', 'Đang chạy'], ['stop', 'Đã dừng']]);
  const set = async (s, start, stop) => {
    if (!await review({kind: 'service', id: s.name, start, stop}, 'Duyệt thay đổi dịch vụ', 'Duyệt và đổi')) return false;
    toast(`${s.display}: ${START[start].toLowerCase()}`); await draw(true); return true;
  };
  const draw = async fresh => {
    const all = await load('services', fresh), t = q.value.trim().toLowerCase();
    const list = all.filter(s => (!t || (s.name + ' ' + s.display + ' ' + s.what + ' ' + s.when).toLowerCase().includes(t)) && (!fr.value || (fr.value === 'run') === s.running) && (!fk.value || (fk.value === 'sug' ? s.suggest : s.keep === fk.value)));
    badge('services', all.filter(x => x.suggest).length);
    count.textContent = `Hiện ${nf(list.length)} trên ${nf(all.length)} dịch vụ, ${nf(all.filter(s => s.running).length)} đang chạy`;
    const groups = [...Map.groupBy(list, s => s.group)].sort((a, b) => rank(a[0]) - rank(b[0]) || a[0].localeCompare(b[0], 'vi'));
    box.replaceChildren(list.length ? h('div.multi.wide', {}, groups.map(([g, items]) => h('section', {}, h('h2', {}, `${g === 'Lõi' ? 'Lõi Windows' : g} (${items.length})`),
      h('table.svc', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Dịch vụ và công dụng'), h('th', {}, 'Khi nào cần giữ'), h('th.nw', {}, 'Trạng thái'), h('th.nw', {}, 'Khởi động'))), h('tbody', {}, items.map(s => {
        const sel = h('select', {'aria-label': 'Kiểu khởi động của ' + s.display, disabled: !s.editable || !S.info.admin, title: s.editable ? '' : 'Khóa lại để tránh làm hỏng Windows', onchange: () => run(sel, async () => {
          try { if (!await set(s, sel.value, false)) sel.value = s.start; } catch (e) { sel.value = s.start; throw e; }
        })}, Object.entries(START).map(([v, l]) => h('option', {value: v, selected: v === s.start}, l)));
        return h('tr', {}, h('td', {}, h('strong', {}, s.display), h('div', {}, s.what || 'Không có mô tả'), h('div.d', {}, s.name), s.missing && h('div.d.warn', {}, 'File chương trình không còn: ' + s.path)),
          h('td', {}, h('strong.' + KEEP[s.keep][1], {}, KEEP[s.keep][0]), h('div.d', {}, s.when)),
          h('td.nw.' + (s.running ? 'ok' : 'mute'), {}, s.running ? 'Đang chạy' : 'Đã dừng'),
          h('td', {}, sel, s.suggest ? h('button.btn.small.sug', {type: 'button', disabled: !S.info.admin, onclick: e => run(e.target, () => set(s, s.suggest, true))}, 'Dừng, để thủ công') : null));
      })))))) : empty('Không có dịch vụ nào khớp.'));
  };
  const rank = g => ({'Lõi': -4, 'Bảo mật': -3, 'Cập nhật': -2, 'Mạng': -1, 'Phần mềm cài thêm': 1, 'Chưa phân loại': 2})[g] || 0;
  page.append(head('Dịch vụ', 'Dịch vụ là chương trình chạy ngầm. Mục bắt buộc và nên giữ được khóa lại để không tắt nhầm.', btn('Tải lại', () => draw(true))),
    adminNote('Cần quyền quản trị để thay đổi dịch vụ.') || '', h('div.filters', {}, q, fk, fr), count, box);
  await draw();
}

// ---------- Trang: Lập trình ----------
async function devPage(page) {
  const box = h('div'), extra = h('div'), picks = S.devPicks ??= new Set();
  const input = h('input', {type: 'text', 'aria-label': 'Thư mục chứa dự án', placeholder: 'Để trống: thư mục cá nhân và các ổ khác ổ C:', spellcheck: 'false'});
  const age = h('select', {'aria-label': 'Lọc theo lần dùng cuối', onchange: () => draw()}, [[0, 'Mọi dự án'], [30, 'Không đụng tới hơn 30 ngày'], [90, 'Không đụng tới hơn 90 ngày']].map(([v, l]) => h('option', {value: v}, l)));
  let d, timer;
  const go2 = btn('Xem danh sách để duyệt', async () => {
    const r = await review({kind: 'dev', ids: [...picks]}, 'Duyệt danh sách xóa hẳn'); if (!r) return;
    toast(`Đã xóa ${nf(r.files)} file, ${nf(r.dirs)} thư mục, giải phóng ${size(r.bytes)}`);
    if (r.skipped) toast(`${nf(r.skipped)} mục không xóa được. ${r.skips.slice(0, 3).map(k => `${k.path}: ${k.reason}`).join('\n')}`, true);
    picks.clear(); await api('dev', {path: input.value}); await poll();
  }, '.primary');
  const find = btn('Tìm dự án', async () => { picks.clear(); await api('dev', {path: input.value}); await poll(); });
  const poll = async () => {
    clearTimeout(timer); if (!page.isConnected) return;
    d = await api('dev');
    if (d.running) { box.replaceChildren(h('p.mute', {}, `Đang tìm trong ${d.roots.join(', ')}. Đã xem ${nf(d.dirs)} thư mục, thấy ${nf(d.found)} mục`), btn('Dừng', () => api('devstop', {}))); timer = setTimeout(() => poll().catch(e => toast(e.message, true)), 400); }
    else draw();
  };
  const draw = () => {
    if (!d?.done) return box.replaceChildren(empty('Chưa tìm. WinCare chỉ nhận thư mục tạo lại được bằng một lệnh, trong dự án có file khóa phiên bản hoặc kho git.'));
    const list = d.items.filter(i => Date.now() - i.used > age.value * 864e5), y = main.scrollTop;
    for (const p of [...picks]) if (!list.some(i => i.path === p)) picks.delete(p);
    const sum = l => l.reduce((a, i) => a + i.bytes, 0), sel = list.filter(i => picks.has(i.path));
    go2.disabled = !sel.length;
    box.replaceChildren(list.length ? h('div', {}, h('div.total', {}, size(sum(sel))), h('p.mute', {}, `đã chọn ${nf(sel.length)} trên ${nf(list.length)} mục, tất cả là ${size(sum(list))}`),
      h('div.filters', {}, btn('Chọn tất cả', () => { list.forEach(i => picks.add(i.path)); draw(); }, '.small'), btn('Bỏ chọn hết', () => { picks.clear(); draw(); }, '.small')),
      h('div.rows.multi', {}, list.map(i => h('label.row', {}, h('input', {type: 'checkbox', checked: picks.has(i.path), 'aria-label': 'Xóa ' + i.path, onchange: e => { e.target.checked ? picks.add(i.path) : picks.delete(i.path); draw(); }}),
        h('div.g', {}, h('div.t', {}, i.project.split('\\').pop() + ' ', h('span.mute', {}, i.path.slice(i.project.length + 1))), h('div.d', {}, i.path), h('div.d', {}, `${i.kind}. Có lại bằng: ${i.restore}`)),
        h('div.r', {}, h('b.num.nw', {}, size(i.bytes)), h('div.d.nw', {}, 'Dùng ' + date(i.used))))))) : empty(d.items.length ? 'Không có dự án nào lâu như vậy.' : 'Không tìm thấy thư mục nào dọn được.'));
    main.scrollTop = y;
  };
  const drawExtra = async () => {
    const x = await api('devextra'); if (!page.isConnected) return;
    extra.replaceChildren(h('section', {}, h('h2', {}, `Mô hình AI của Ollama (${x.models.length})`), x.models.length ? h('table', {}, h('tbody', {}, x.models.map(m => h('tr', {}, h('td', {}, h('strong', {}, m.name), h('div.d', {}, 'Tải ' + date(m.mtime) + (m.bytes < m.total ? `. Dùng chung ${size(m.total - m.bytes)} với mô hình khác` : ''))), h('td.r.num.nw', {}, size(m.total)),
        h('td.r', {}, btn('Xóa', async () => { const r = await review({kind: 'ollama', ids: [m.name]}, 'Duyệt xóa mô hình ' + m.name); if (r) { toast(`Đã giải phóng ${size(r.bytes)}` + (r.skipped ? `. ${r.skipped} file không xóa được, hãy thoát Ollama rồi thử lại` : '')); await drawExtra(); } }, '.small')))))) : empty('Không thấy mô hình nào trong ' + x.modelDir)),
      h('section', {}, h('h2', {}, 'Docker và WSL'), x.disks.length ? h('table', {}, h('tbody', {}, x.disks.map(v => h('tr', {}, h('td', {}, h('strong', {}, v.name), h('div.d', {}, v.path), h('div.d', {}, v.tip)), h('td.r.num.nw', {}, size(v.bytes)))))) : empty('Không có ổ đĩa ảo nào.'), x.disks.length ? h('p.sub', {}, 'WinCare chỉ hiện dung lượng, không xóa, vì bên trong là dữ liệu và hệ điều hành của bạn.') : null));
  };
  extra.className = 'panels';
  input.addEventListener('keydown', e => e.key === 'Enter' && find.click());
  page.append(head('Lập trình', 'Dọn thứ công cụ lập trình tự sinh ra và tải lại được. Mã nguồn của bạn không bị đụng tới.'),
    h('div.head.tight', {}, h('h2', {}, 'Thư mục sinh ra trong dự án'), go2), h('div.filters', {}, input, age, find), box, extra);
  page.append(...await cleaner('dev', 'Bộ đệm của công cụ', 'Dùng chung cho mọi dự án. Lần cài gói hoặc biên dịch tiếp theo sẽ chậm hơn vì phải tải lại.'));
  await Promise.all([poll(), drawExtra()]);
}

// ---------- Trang: Theo dõi ----------
// Biểu đồ đường một thước đo. Khoảng máy tắt hoặc ngủ được để trống, không nối liền.
function lineChart(title, points, k, unit, top) {
  const pts = points.filter(p => p[k] > 0 || k < 3), W = 900, H = 130;
  if (pts.length < 2) return null;
  const t0 = pts[0][0], span = pts.at(-1)[0] - t0 || 1, hi = top || Math.max(...pts.map(p => p[k])) * 1.15, gaps = pts.slice(1).map((p, i) => p[0] - pts[i][0]).sort((a, b) => a - b), brk = Math.max(6e5, gaps[gaps.length >> 1] * 3);
  const X = p => (p[0] - t0) / span * W, Y = p => H - Math.min(1, p[k] / hi) * (H - 4), when = t => new Date(t).toLocaleString('vi-VN', {day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit'});
  const svg = svgEl('svg', {viewBox: `0 0 ${W} ${H}`, preserveAspectRatio: 'none', class: 'temps tall', role: 'img', 'aria-label': title});
  const cur = svgEl('line', {y1: 0, y2: H, class: 'cursor', x1: -9, x2: -9});
  for (const f of [.5, 1]) svg.append(svgEl('line', {x1: 0, x2: W, y1: H - f * (H - 4), y2: H - f * (H - 4), class: 'grid'}));
  svg.append(svgEl('path', {d: pts.map((p, i) => (i && p[0] - pts[i - 1][0] < brk ? 'L' : 'M') + X(p).toFixed(1) + ' ' + Y(p).toFixed(1)).join(''), class: 'l1'}), cur);
  const avg = pts.reduce((a, p) => a + p[k], 0) / pts.length, max = pts.reduce((a, p) => p[k] > a[k] ? p : a), idle = `Trung bình ${nf(avg)}${unit}, cao nhất ${nf(max[k])}${unit} lúc ${when(max[0])}`, read = h('span.mute', {}, idle);
  svg.addEventListener('pointermove', e => { const b = svg.getBoundingClientRect(), x = (e.clientX - b.left) / b.width * W, p = pts.reduce((a, q) => Math.abs(X(q) - x) < Math.abs(X(a) - x) ? q : a);
    cur.setAttribute('x1', X(p)); cur.setAttribute('x2', X(p)); read.textContent = `${when(p[0])}: ${nf(p[k])}${unit}`; });
  svg.addEventListener('pointerleave', () => { cur.setAttribute('x1', -9); cur.setAttribute('x2', -9); read.textContent = idle; });
  return h('section.chart', {}, h('div.head.tight', {}, h('h2', {}, title), read), h('div.plot', {}, h('span.axis', {}, nf(hi) + unit), svg), h('div.axisx', {}, h('span', {}, when(t0)), h('span', {}, when(pts.at(-1)[0]))));
}

async function monitorPage(page) {
  const box = h('div', {}, empty('Đang đọc lịch sử'));
  const range = h('select', {'aria-label': 'Khoảng thời gian', onchange: () => draw().catch(e => toast(e.message, true))}, [[3, '3 giờ qua'], [24, '24 giờ qua'], [168, '7 ngày qua'], [720, '30 ngày qua']].map(([v, l]) => h('option', {value: v, selected: v === 24}, l)));
  const draw = async () => {
    const d = await api('monitor?hours=' + range.value); if (!page.isConnected) return;
    const toggle = on => btn(on ? 'Bật theo dõi nền' : 'Tắt theo dõi nền', async () => { if (await review({kind: 'monitor', on}, on ? 'Duyệt bật theo dõi nền' : 'Duyệt tắt theo dõi nền', on ? 'Duyệt và bật' : 'Duyệt và tắt')) { delete cache.startup; toast(on ? 'Đã bật. Biểu tượng WinCare nằm ở khay hệ thống' : 'Đã tắt theo dõi nền'); setTimeout(() => draw().catch(() => {}), 1200); } }, on ? '.primary' : '');
    const ram = h('select', {'aria-label': 'Ngưỡng cảnh báo RAM', onchange: () => run(ram, async () => { await api('monset', {limit: Number(ram.value)}); toast('Sẽ báo khi RAM vượt ' + ram.value + '%'); })}, [80, 85, 90, 95].map(v => h('option', {value: v, selected: v === d.settings.ram}, `trên ${v}%`)));
    const hs = d.history, state = d.running ? ['ok', 'Đang theo dõi', 'Đo mỗi phút một lần, kể cả khi đóng cửa sổ này.'] : d.enabled ? ['warn', 'Đã bật nhưng chưa chạy', 'Sẽ tự chạy ở lần đăng nhập sau. Tắt rồi bật lại để chạy ngay.'] : ['none', 'Đang tắt', 'Bật để WinCare ghi lại lịch sử và báo khi có chuyện, không cần mở cửa sổ.'];
    box.replaceChildren(h('div.rows', {}, h('div.row', {}, h('div.mark.' + state[0]), h('div.g', {}, h('div.t', {}, state[1]), h('div.d', {}, state[2])), d.running ? btn('Thử thông báo', () => api('montest', {}), '.small') : null, toggle(!(d.enabled || d.running)))),
      h('h2', {}, 'Khi nào WinCare báo'), h('ul.rules', {}, h('li', {}, 'RAM ', ram, ' liên tục 5 phút, kèm tên ứng dụng dùng nhiều nhất'), ['Một ứng dụng tăng RAM đều suốt 2 giờ, dấu hiệu rò rỉ bộ nhớ', 'GPU từ 90 °C trong 3 phút', 'Ổ đĩa còn trống dưới 5%, riêng ổ C: dưới 10 GB', 'Ổ cứng còn dưới 20% tuổi thọ ghi (ổ NVMe), hoặc Windows báo ổ có vấn đề'].map(t => h('li', {}, t))),
      hs.points.length > 1 ? h('div', {}, h('div.panels', {}, [lineChart('RAM', hs.points, 1, '%', 100), lineChart('CPU', hs.points, 2, '%', 100), lineChart('Nhiệt độ GPU', hs.points, 3, ' °C')].filter(Boolean)),
        h('div.panels', {}, h('section', {}, h('h2', {}, 'Ứng dụng dùng nhiều RAM nhất'), h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Ứng dụng'), h('th.r', {}, 'Trung bình'), h('th.r', {}, 'Cao nhất'))), h('tbody', {}, hs.apps.map(a => h('tr', {}, h('td', {}, a.name), h('td.r.num.nw', {}, size(a.avg)), h('td.r.num.nw', {}, size(a.max))))))), alerts(d)))
        : h('div', {}, empty(d.running ? 'Đang thu thập. Biểu đồ hiện ra sau vài phút.' : 'Chưa có lịch sử trong khoảng thời gian này.'), alerts(d)));
  };
  const alerts = d => h('section', {}, h('h2', {}, 'Cảnh báo gần đây'), d.alerts.length ? h('div.rows', {}, [...d.alerts].reverse().slice(0, 15).map(a => h('div.row', {}, h('div.mark.warn'), h('div.g', {}, h('div.t', {}, a.title), h('div.d', {}, a.text)), h('span.mute.nw', {}, new Date(a.t).toLocaleString('vi-VN', {day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit'}))))) : empty('Chưa có cảnh báo nào.'));
  page.append(head('Theo dõi', 'Lịch sử và cảnh báo khi bạn không mở WinCare.', range), box);
  await draw();
  S.timers.push(setInterval(() => { if (!document.hidden && document.activeElement?.tagName !== 'SELECT' && !$('#review').open) draw().catch(() => {}); }, 60000));
}

// ---------- Trang: Bộ nhớ ----------
const MEMKIND = [['app', 'Ứng dụng đang mở', 's1'], ['background', 'Phần mềm chạy ngầm', 's2'], ['service', 'Dịch vụ', 's3'], ['windows', 'Windows', 's4'], ['compressed', 'Bộ nhớ nén', 's7'], ['other', 'Nhân và phần dùng chung', 'rest'], ['free', 'Còn trống', 'free']];
async function memoryPage(page) {
  const top = h('div'), box = h('div.panels'), tabBox = h('div'), opened = new Set(), full = new Set();
  let data, tabs;
  const pct = b => nf(b / data.total * 100, 1) + '%';
  const what = a => a.what || (a.desc && a.desc !== a.name ? a.desc : '') || (a.company ? 'Phần mềm của ' + a.company : 'Chưa rõ công dụng. Tìm tên ' + a.exe + ' trên mạng để biết thêm');
  const appRow = a => {
    const id = a.kind + a.exe + a.name, many = a.parts.length > 1 || a.count > 1, on = opened.has(id);
    return [h('tr', {}, h('td', {}, many ? h('button.linky', {type: 'button', 'aria-expanded': String(on), onclick: () => { on ? opened.delete(id) : opened.add(id); draw(); }}, a.name) : h('strong', {}, a.name),
        h('span.mute', {}, a.count > 1 ? ` ${a.count} tiến trình` : ''), h('div.d', {}, what(a)), h('div.d', {}, a.exe)),
        h('td.r.num.nw', {}, nf(a.cpu, 1) + '%'), h('td.r.num.nw', {}, size(a.ram), h('div.d', {}, pct(a.ram)))),
      on ? a.parts.map(p => h('tr.part', {}, h('td', {}, p.role, h('span.mute', {}, p.count > 1 ? ` ${p.count} tiến trình, lớn nhất ${size(p.max)}` : '')), h('td'), h('td.r.num.nw', {}, size(p.ram)))) : null];
  };
  const svcRow = a => h('tr', {}, h('td', {}, a.svcs.map(s => h('div.sv', {}, h('strong', {}, s.display), h('div', {}, s.what || 'Không có mô tả'), h('div.d', {}, h('strong.' + KEEP[s.keep][1], {}, KEEP[s.keep][0] + '. '), s.when))),
      a.svcs.length > 1 ? h('div.d', {}, `${a.svcs.length} dịch vụ này chạy chung một tiến trình nên không tách riêng RAM được`) : null),
    h('td.r.num.nw', {}, nf(a.cpu, 1) + '%'), h('td.r.num.nw', {}, size(a.ram), h('div.d', {}, pct(a.ram))));
  const sect = (kind, title, sub, act) => {
    const all = data.apps.filter(a => a.kind === kind || kind === 'windows' && a.kind === 'compressed'), n = full.has(kind) ? all.length : 10;
    if (!all.length) return null;
    return h('section', {}, h('div.head.tight', {}, h('h2', {}, `${title}: ${size(all.reduce((s, a) => s + a.ram, 0))}`), act), sub && h('p.mute', {}, sub),
      h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Tên và công dụng'), h('th.r', {}, 'CPU'), h('th.r', {}, 'RAM'))), h('tbody', {}, all.slice(0, n).map(kind === 'service' ? svcRow : appRow))),
      all.length > 10 ? h('p', {}, h('button.btn.small.more', {type: 'button', onclick: () => { full.has(kind) ? full.delete(kind) : full.add(kind); draw(); }}, full.has(kind) ? 'Thu gọn' : `Xem cả ${all.length} mục`)) : null);
  };
  const draw = () => {
    const y = main.scrollTop, by = k => k === 'other' ? data.other : k === 'free' ? data.total - data.used : data.apps.filter(a => a.kind === k).reduce((s, a) => s + a.ram, 0);
    const seg = MEMKIND.map(([k, l, c]) => [l, c, by(k)]).filter(x => x[2] > 0);
    top.replaceChildren(h('div.total', {}, `${size(data.used)} / ${size(data.total)}`), h('p.mute', {}, `Đang dùng ${pct(data.used)}. ` + (data.used / data.total > .85 ? 'RAM gần đầy, máy có thể chậm. Đóng bớt mục đứng đầu danh sách.' : 'Windows giữ dữ liệu hay dùng trong RAM nên dùng 50 đến 80% là bình thường.')),
      h('div.membar', {role: 'img', 'aria-label': seg.map(x => `${x[0]} ${size(x[2])}`).join(', ')}, seg.map(x => h('i', {style: `background:var(--${x[1]});flex:${(x[2] / data.total * 100).toFixed(2)} 1 0`, title: `${x[0]}: ${size(x[2])}`}))),
      h('div.legend', {}, seg.map(x => h('span', {}, h('i.sw', {style: `background:var(--${x[1]})`}), x[0], h('b.num', {}, size(x[2]))))));
    box.replaceChildren(...[sect('app', 'Ứng dụng đang mở', 'Bấm vào tên để xem RAM nằm ở tab, tiện ích mở rộng hay phần nào.'), sect('background', 'Phần mềm chạy ngầm', 'Không có cửa sổ nào đang hiện. Đây là nơi nên xem đầu tiên khi muốn giảm RAM.', btn('Tắt bớt lúc khởi động', () => go('startup'), '.small')),
      sect('service', 'Dịch vụ đang chạy', 'Chương trình nền do Windows và phần mềm cài thêm đăng ký.', btn('Quản lý dịch vụ', () => go('services'), '.small')), sect('windows', 'Windows', 'Thành phần của hệ điều hành, nên để yên.')].filter(Boolean));
    main.scrollTop = y;
  };
  const drawTabs = () => {
    const l = [...tabs.tabs].sort((a, b) => b.ram - a.ram || a.asleep - b.asleep), known = l.filter(t => t.ram), n = full.has('tabs') ? l.length : 20;
    if (!l.length) return tabBox.replaceChildren(h('p.mute', {}, 'Không thấy tab nào. Hãy mở cửa sổ trình duyệt rồi đọc lại. Tab trong cửa sổ đã đóng nhưng còn chạy ngầm sẽ không hiện ở đây.'));
    tabBox.replaceChildren(h('p.mute', {}, `${nf(l.length)} tab trong ${nf(tabs.windows)} cửa sổ, ${nf(l.filter(t => t.asleep).length)} tab đang ngủ.` + (known.length ? ` Các tab có số liệu dùng ${size(known.reduce((s, t) => s + t.ram, 0))}.` : '')),
      known.length < l.filter(t => !t.asleep).length ? h('div.note.info', {}, h('span', {}, `${nf(l.filter(t => !t.asleep).length - known.length)} tab chưa có số RAM vì trình duyệt không cung cấp. Hãy bật "Show tab memory usage" trong Cài đặt, Giao diện của trình duyệt, chờ một hai phút rồi đọc lại. Xem ngay thì nhấn Shift + Esc trong trình duyệt.`)) : '',
      h('div.multi', {}, h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Tab'), h('th', {}, 'Trình duyệt'), h('th.r', {}, 'RAM'))), h('tbody', {}, l.slice(0, n).map(t => h('tr', {}, h('td', {}, h('strong', {}, t.title), t.high ? h('div.d.warn', {}, 'Trình duyệt đánh giá là tốn nhiều RAM') : null), h('td.nw', {}, t.browser), h('td.r.num.nw', {}, t.ram ? size(t.ram) : t.asleep ? h('span.mute', {}, 'Đang ngủ') : '–')))))),
      l.length > 20 ? h('p', {}, h('button.btn.small.more', {type: 'button', onclick: () => { full.has('tabs') ? full.delete('tabs') : full.add('tabs'); drawTabs(); }}, full.has('tabs') ? 'Thu gọn' : `Xem cả ${l.length} tab`)) : '');
  };
  const readTabs = btn('Đọc danh sách tab', async b => { b.textContent = 'Đang đọc, mất vài giây'; try { tabs = await api('tabs'); if (page.isConnected) drawTabs(); } finally { b.textContent = tabs ? 'Đọc lại danh sách tab' : 'Đọc danh sách tab'; } });
  page.append(head('Bộ nhớ', 'RAM đang nằm ở đâu, và từng thứ dùng để làm gì.', btn('Mở Task Manager', () => api('settings', {id: 'taskmgr'}))), top,
    h('section', {}, h('div.head.tight', {}, h('h2', {}, 'Tab trình duyệt'), readTabs), tabBox), box);
  tabBox.append(h('p.mute', {}, 'WinCare đọc tên tab và mức RAM mà trình duyệt báo qua kênh trợ năng của Windows. Không đọc nội dung trang và không lưu lại.'));
  const read = async () => { data = await api('memory'); if (page.isConnected) draw(); };
  await read();
  S.timers.push(setInterval(() => { if (!document.hidden && !box.contains(document.activeElement?.closest?.('select'))) read().catch(() => {}); }, 4000));
}

// ---------- Trang: Thiết bị ----------
async function devicesPage(page) {
  const box = h('div', {}, empty('Đang đọc danh sách thiết bị'));
  const f = h('select', {'aria-label': 'Lọc', onchange: () => draw()}, [['', 'Tất cả'], ['on', 'Đang kết nối'], ['off', 'Không kết nối']].map(([v, l]) => h('option', {value: v}, l)));
  const q = h('input', {type: 'search', placeholder: 'Tìm thiết bị hoặc mạng Wi-Fi', 'aria-label': 'Tìm thiết bị', oninput: () => draw()});
  const state = on => h('td.nw.' + (on ? 'ok' : 'mute'), {}, on ? 'Đang kết nối' : 'Không kết nối'), when = t => t > 1e11 ? date(t) : '–';
  const draw = async fresh => {
    const d = await load('devices', fresh); if (!page.isConnected) return;
    const t = q.value.trim().toLowerCase(), ok = x => (!f.value || (f.value === 'on') === x.active) && (!t || (x.name + ' ' + (x.kind || '') + ' ' + (x.maker || '')).toLowerCase().includes(t));
    const sect = (title, all, empt, table, act) => { const l = all.filter(ok); return h('section', {}, h('div.head.tight', {}, h('h2', {}, `${title} (${all.filter(x => x.active).length} đang kết nối, ${all.length} tổng cộng)`), act), l.length ? table(l) : empty(all.length ? 'Không có mục nào khớp bộ lọc.' : empt)); };
    const dev = l => h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Thiết bị'), h('th', {}, 'Loại'), h('th.nw', {}, 'Trạng thái'), h('th.nw', {}, 'Lần cuối cắm hoặc rút'))), h('tbody', {}, l.map(x => h('tr', {}, h('td', {}, h('strong', {}, x.name), x.maker ? h('div.d', {}, x.maker) : null, x.problem && x.problem !== 22 ? h('div.d.warn', {}, 'Thiết bị ' + (PNP[x.problem] || 'gặp lỗi mã ' + x.problem)) : null), h('td', {}, x.kind), state(x.active), h('td.nw', {}, when(x.last))))));
    const by = k => d.devices.filter(k);
    box.className = 'panels';
    box.replaceChildren(
      sect('Wi-Fi đã lưu', d.wifi, d.wifiNote || 'Chưa lưu mạng nào.', l => h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Mạng'), h('th.nw', {}, 'Trạng thái'), h('th.nw', {}, 'Kết nối gần nhất'), h('th'))), h('tbody', {}, l.map(w => h('tr', {}, h('td', {}, h('strong', {}, w.name), h('div.d', {}, w.card)), state(w.active), h('td.nw', {}, when(w.last)),
        h('td.r', {}, w.policy ? h('span.mute', {}, 'Do công ty cài') : btn('Quên mạng', async () => { if (await review({kind: 'wifi', id: w.id}, 'Duyệt quên mạng Wi-Fi', 'Duyệt và quên')) { toast('Đã quên ' + w.name); await draw(true); } }, '.small')))))), btn('Cài đặt Wi-Fi', () => api('settings', {id: 'wifi'}), '.small')),
      sect('Bluetooth', by(x => x.link === 'Bluetooth'), 'Chưa ghép đôi thiết bị nào.', dev, btn('Cài đặt Bluetooth', () => api('settings', {id: 'bluetooth'}), '.small')),
      sect('USB và thiết bị ngoại vi khác', by(x => x.link !== 'Bluetooth' && x.link !== 'Màn hình'), 'Không có thiết bị nào.', dev, null),
      sect('Màn hình', by(x => x.link === 'Màn hình'), 'Không có màn hình nào.', dev, null));
  };
  page.append(head('Thiết bị', 'Mọi Wi-Fi, Bluetooth và thiết bị ngoại vi từng kết nối với máy này.', btn('Đọc lại', () => draw(true))), h('div.filters', {}, q, f), box);
  await draw(true);
  S.timers.push(setInterval(() => { if (!document.hidden && !$('#review').open) draw(true).catch(() => {}); }, 10000));
}

// ---------- Trang: Ứng dụng ----------
async function appsPage(page) {
  const left = h('div'), box = h('div'), q = h('input', {type: 'search', placeholder: 'Tìm ứng dụng', 'aria-label': 'Tìm ứng dụng', oninput: () => draw()});
  const drawLeft = async fresh => {
    const ls = await load('leftovers', fresh), groups = Map.groupBy(ls, l => l.group);
    badge('apps', ls.length);
    left.replaceChildren(h('h2', {}, 'Thiết lập thừa'), h('div', {}, ls.length ? [...groups].map(([g, items]) => h('div', {}, h('p.mute.group', {}, g), h('div.rows', {}, items.map(l => h('div.row', {}, h('div.g', {}, h('div.t', {}, l.name), h('div.d', {}, l.detail)),
      l.admin && !S.info.admin ? h('span.mute.nw', {}, 'Cần quyền quản trị') : btn('Xóa', async () => { if (!await review({kind: 'leftover', id: l.id}, 'Duyệt xóa thiết lập thừa', 'Duyệt và xóa')) return; toast('Đã xóa. Có thể khôi phục trong mục Hoàn tác'); await drawLeft(true); }, '.small')))), h('br'))) : empty('Không tìm thấy thiết lập thừa nào.')));
  };
  const draw = async () => {
    const t = q.value.trim().toLowerCase(), list = (await load('apps')).filter(a => (a.name + a.publisher).toLowerCase().includes(t));
    const d = s => /^\d{8}$/.test(s) ? date(`${s.slice(0, 4)}-${s.slice(4, 6)}-${s.slice(6)}`) : '–';
    box.replaceChildren(h('div.multi', {}, h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, `${list.length} ứng dụng`), h('th.nw', {}, 'Ngày cài'), h('th.r.nw', {}, 'Dung lượng'))),
      h('tbody', {}, list.map(a => h('tr', {}, h('td', {}, h('strong', {}, a.name), h('div.d', {}, [a.publisher, a.version].filter(Boolean).join(', '))), h('td.nw', {}, d(a.date)), h('td.r.num.nw', {}, a.bytes ? size(a.bytes) : '–')))))));
  };
  page.append(head('Ứng dụng', 'Dung lượng do từng ứng dụng tự khai báo nên chỉ là ước lượng.', btn('Gỡ ứng dụng trong Windows', () => api('settings', {id: 'apps'}))), left, h('h2', {}, 'Đã cài đặt'), h('div.filters', {}, q), box);
  await Promise.all([drawLeft(true), draw()]);
}

// ---------- Trang: Công cụ ----------
async function toolsPage(page) {
  const ds = (await load('drives')).filter(d => d.fixed && !d.cloud), sel = h('select', {'aria-label': 'Ổ đĩa'}, ds.map(d => h('option', {value: d.path}, driveName(d))));
  const t = (name, desc, id, label = 'Chạy') => h('div.row', {}, h('div.g', {}, h('div.t', {}, name), h('div.d', {}, desc)), btn(label, () => review({kind: 'tool', id, drive: sel.value}, 'Duyệt lệnh sẽ chạy', 'Duyệt và chạy')));
  page.append(head('Công cụ', 'Lệnh chính thức của Windows. WinCare hiện đúng dòng lệnh để bạn duyệt trước khi chạy trong cửa sổ riêng.'),
    h('h2', {}, 'Ổ đĩa'), h('div.filters', {}, sel),
    h('div.rows', {}, t('Tối ưu ổ đĩa', 'TRIM cho SSD, chống phân mảnh cho HDD. Không đổi nội dung file', 'optimize'), t('Kiểm tra lỗi ổ đĩa', 'Chỉ đọc và báo lỗi, không sửa', 'chkdsk')),
    h('h2', {}, 'Windows'),
    h('div.rows', {}, t('Tạo điểm khôi phục', 'Nên làm trước khi thay đổi dịch vụ. Windows chỉ tạo tối đa một điểm mỗi 24 giờ', 'restore'), t('Kiểm tra file hệ thống', 'Tìm file Windows bị hỏng, không sửa', 'sfc'),
      t('Kiểm tra kho thành phần Windows', 'DISM kiểm tra phần hỏng, không sửa', 'dism'), t('Xem dung lượng bản cập nhật cũ', 'Phân tích WinSxS, không xóa', 'compact'), t('Xóa bộ đệm DNS', 'Chỉ xóa trong RAM. Thử khi có trang web không mở được', 'dns')),
    h('p.sub', {}, 'WinCare không chạy các lệnh sửa như sfc /scannow, vì Windows tự chọn file cần thay trong lúc chạy nên không thể đưa danh sách ra duyệt trước. Nếu bước kiểm tra báo lỗi, bạn có thể tự chạy lệnh đó trong Terminal.'),
    h('h2', {}, 'Mở nhanh'),
    h('div.filters', {}, [['taskmgr', 'Task Manager'], ['storage', 'Bộ nhớ và Windows.old'], ['update', 'Windows Update'], ['security', 'Bảo mật Windows'], ['devices', 'Device Manager'], ['logs', 'Nhật ký lỗi của WinCare']].map(([id, l]) => btn(l, () => api('settings', {id})))));
}

// ---------- Trang: Hoàn tác ----------
async function undoPage(page) {
  const rows = h('div.rows.multi');
  const draw = async () => {
    const js = await api('journal');
    rows.replaceChildren(...js.length ? js.map(j => h('div.row', {}, h('div.g', {}, h('div.t', {}, j.title), h('div.d', {}, new Date(j.time).toLocaleString('vi-VN'))),
      j.hive === 'HKLM' && !S.info.admin ? h('span.mute', {}, 'Cần quyền quản trị') : btn('Hoàn tác', async () => { if (!await review({kind: 'undo', id: j.id}, 'Duyệt hoàn tác', 'Duyệt và hoàn tác')) return; for (const k of ['services', 'startup', 'apps', 'leftovers']) delete cache[k]; toast('Đã hoàn tác'); await draw(); }, '.small'))) : [empty('Chưa có thay đổi nào. Khi bạn đổi dịch vụ, mục khởi động hoặc xóa thiết lập thừa, chúng sẽ xuất hiện ở đây.')]);
  };
  page.append(head('Hoàn tác', 'Khôi phục thiết lập về như trước khi thay đổi. File đã dọn thì không khôi phục được.'), adminNote('Thay đổi cấp hệ thống cần quyền quản trị để hoàn tác.') || '', rows);
  await draw();
}

// ---------- Điều hướng ----------
const PAGES = {overview: ['Tổng quan', overview], memory: ['Bộ nhớ', memoryPage], monitor: ['Theo dõi', monitorPage], disks: ['Ổ cứng', disksPage], hardware: ['Phần cứng', hardwarePage], devices: ['Thiết bị', devicesPage], clean: ['Dọn dẹp', cleanPage], dev: ['Lập trình', devPage], space: ['Dung lượng', spacePage], startup: ['Khởi động', startupPage],
  services: ['Dịch vụ', servicesPage], apps: ['Ứng dụng', appsPage], tools: ['Công cụ', toolsPage], undo: ['Hoàn tác', undoPage]};
const nav = {};
for (const [id, [label]] of Object.entries(PAGES)) $('#nav').append(nav[id] = h('button', {type: 'button', onclick: () => go(id)}, label));
function badge(id, n) { nav[id].querySelector('i')?.remove(); if (n) nav[id].append(h('i', {title: n + ' mục cần xem'}, String(n))); }

async function go(id) {
  S.timers.forEach(clearInterval); S.timers = [];
  for (const [k, b] of Object.entries(nav)) k === id ? b.setAttribute('aria-current', 'page') : b.removeAttribute('aria-current');
  // Mỗi lần mở trang dùng một khung mới: trang cũ còn đang tải sẽ không ghi đè lên.
  const page = h('div.page'); main.replaceChildren(page); main.scrollTop = 0;
  try { await PAGES[id][1](page); }
  catch (e) { page.replaceChildren(empty(e.message)); }
}

(async () => {
  try { await hello(); S.info = await api('info'); } catch (e) { return main.append(empty(e.message)); }
  $('#host').textContent = S.info.host;
  $('#ver').textContent = S.info.version;
  $('#ver').title = 'Phiên bản đang chạy';
  $('#rights').append(...S.info.admin ? ['Đang chạy với quyền quản trị'] : ['Đang chạy với quyền thường', btn('Mở với quyền quản trị', elevate, '.small')]);
  setInterval(() => api('info').catch(() => {}), 20000); // báo cho exe biết cửa sổ còn mở
  load('leftovers').then(l => badge('apps', l.length)).catch(() => {});
  load('services').then(l => badge('services', l.filter(s => s.suggest).length)).catch(() => {});
  go('overview');
})();
