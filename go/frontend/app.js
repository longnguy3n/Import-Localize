import {$, api, drag, el, grid, onBusy, reason, run, task} from './core.js';
import {openChanges, openDesc, openDuplicates, openFixes, openHelp, openLengths, openMapping, openMarks, openSettings} from './dialogs.js';

// Each direction keeps its own preview, message and backup button.
const views = {upload: {plan: null, status: '', backup: false}, download: {plan: null, status: '', backup: false}};
let state, plan = null, operation = '', saving = Promise.resolve();

const upload = () => state.settings.direct_direction === 'upload';
const say = text => { $('status').textContent = text; if (state) views[state.settings.direct_direction].status = text; };

// ---- log ---------------------------------------------------------------------

const levels = {info: 'INFO', success: 'SUCCESS', warning: 'WARNING', error: 'FAIL'};

function log(level, text) {
  $('log').append(el('div', {class: 'row ' + level}, el('span', {class: 'muted'}, new Date().toLocaleTimeString('vi', {hour12: false})), el('b', {}, `[${level}]:`), el('span', {class: 'pre grow'}, text)));
  while ($('log').children.length > 1000) $('log').firstChild.remove();
  $('log').scrollTop = $('log').scrollHeight;
  latest(level, text);
  if (level === 'FAIL') expandLog(true);
}

function latest(level, text) {
  const line = text.replaceAll('\n', ' ') || 'Chưa có hoạt động.';
  $('lastLog').className = level === 'INFO' ? 'muted' : level;
  $('lastLog').textContent = {WARNING: 'Cảnh báo · ', FAIL: 'Lỗi · '}[level] ? {WARNING: 'Cảnh báo · ', FAIL: 'Lỗi · '}[level] + line : line;
  $('lastLog').title = text;
}

function expandLog(on) {
  $('log').hidden = $('clearLog').hidden = !on;
  $('lastLog').hidden = on;
  document.body.classList.toggle('logging', on);
  $('logCard').classList.toggle('open', on);
  $('toggleLog').textContent = on ? 'Thu gọn nhật ký' : 'Hiện nhật ký';
  $('toggleLog').setAttribute('aria-expanded', on);
  $('log').scrollTop = $('log').scrollHeight;
}

// ---- state --------------------------------------------------------------------

async function refresh(next) {
  const before = state;
  state = next ?? await api.State();
  const stale = before && (before.files.join() !== state.files.join() || before.issues.join() !== state.issues.join());
  if (stale) forget();
  open(state.settings.direct_direction);
  if (plan && operation === '' && !state.planned) invalidate();
  render();
  return state;
}

// save applies a setting and returns the new state, or null after an error.
function save(change) {
  const result = saving.then(change).then(refresh, async error => { log('FAIL', reason(error)); await refresh(); return null; });
  saving = result.catch(() => {});
  return result;
}

function hint() {
  const missing = [!state.settings.sheet_url && 'Dán link Google Sheets.', !state.files.length && 'Chọn thư mục Unity locale.'].filter(Boolean);
  return missing.join(' ') || 'Bấm Xem trước để đối chiếu dữ liệu trước khi ghi.';
}

// open shows what the given direction last displayed.
function open(direction) {
  const view = views[direction];
  plan = view.plan;
  $('status').textContent = view.status;
  $('backup').hidden = !view.backup;
}

function keep(next, backup = false) {
  const view = views[state.settings.direct_direction];
  plan = view.plan = next;
  view.backup = backup;
  $('backup').hidden = !backup;
}

function invalidate() {
  keep(null);
  say(hint());
}

// forget drops both previews because their source or target changed.
function forget() {
  for (const view of Object.values(views)) Object.assign(view, {plan: null, status: '', backup: false});
}

function render() {
  const s = state.settings, files = state.files.length, issues = state.issues.length;
  $('version').textContent = 'v' + state.version;
  if (document.activeElement !== $('link')) $('link').value = s.sheet_url;
  $('folder').value = $('folder').title = s.unity_folder;
  for (const input of document.querySelectorAll('input[name=direction]')) input.checked = input.value === s.direct_direction;
  $('files').hidden = !s.unity_folder;
  $('files').firstElementChild.textContent = issues ? `${issues} lỗi` : `${files} tệp`;
  $('files').lastElementChild.replaceChildren(...[...state.issues, ...state.files, ...(files || issues ? [] : ['Chưa có locale_<mã>.asset'])].map(name => el('div', {}, name)));
  $('chooseFolder').textContent = s.unity_folder ? 'Đổi…' : 'Chọn…';
  $('folderMenu').hidden = !s.unity_folder;
  $('folderIssues').textContent = state.issues[0] ?? '';
  $('checks').firstElementChild.textContent = state.marks ? `Kiểm tra dữ liệu · ${state.marks} dấu Desc` : 'Kiểm tra dữ liệu';
  document.querySelector('[data-open=marks]').textContent = `Dấu Desc chờ xuất (${state.marks})…`;
  for (const name of ['duplicates', 'desc']) document.querySelector(`[data-open=${name}]`).disabled = !files || issues > 0;
  if (!$('status').textContent) say(hint());
  renderPlan();
  controls();
}

function controls() {
  if (!state) return;
  const busy = task.busy, s = state.settings, ready = plan && !plan.done && plan.changes > 0;
  for (const control of document.querySelectorAll('#link, #chooseFolder, #clearFolder, #sheetSettings, #openSettings, input[name=direction]')) control.disabled = busy;
  for (const menu of [$('checks'), $('folderMenu')]) menu.classList.toggle('disabled', busy);
  $('rescan').disabled = busy || !s.unity_folder;
  $('openSheet').disabled = !/\/d\/[\w-]+/.test(s.sheet_url) && !/[?&]id=[\w-]+/.test(s.sheet_url);
  $('apply').textContent = upload() ? 'Ghi lên Sheet' : 'Ghi vào Unity';
  $('apply').disabled = busy || !ready;
  $('apply').className = ready ? 'primary' : '';
  $('preview').className = ready ? '' : 'primary';
  $('preview').disabled = busy || !s.sheet_url || !state.files.length || state.issues.length > 0;
  const mine = busy && operation !== '';
  $('busy').hidden = $('stop').hidden = !mine;
  if (!mine) { $('stop').disabled = false; $('bar').removeAttribute('value'); }
}

onBusy(controls);

// ---- transfer ---------------------------------------------------------------------

let drawn;

function renderPlan() {
  $('plan').hidden = !plan;
  if (!plan || drawn === plan) return;
  drawn = plan;
  const kinds = [['added', 'added'], ['removed', 'removed'], ['changed', 'updated'], ['unchanged', 'unchanged']];
  $('plan').replaceChildren(grid('plan', ['Nguồn · xem chi tiết', 'Đích', 'Trước → Sau', 'Thêm', 'Xóa', 'Sửa', 'Giữ'], el('tbody', {}, plan.pairs.map((pair, i) => {
    const [source, target] = plan.upload ? [pair.asset, pair.tab] : [pair.tab, pair.asset];
    const open = status => () => openChanges(i, source, target, pair.stats, status);
    const cell = (text, status, className) => el('td', {tabIndex: 0, onclick: open(status), onkeydown: e => { if (e.key === 'Enter') open(status)(); }}, className ? el('span', {class: 'chip ' + className}, text) : text);
    return el('tr', {title: [`${source} → ${target}`, pair.summary, ...pair.warnings, 'Bấm hoặc nhấn Enter để xem chi tiết theo key.'].join('\n')},
      cell(source, ''), cell(target, ''), cell(`${pair.stats.before} → ${pair.stats.after}`, ''), kinds.map(([status, field]) => cell(String(pair.stats[field]), status, status)));
  })), null, true));
}

function intent() {
  const of = action => plan.pairs.filter(p => p.action === action).length;
  const created = of('create'), replaced = of('update'), same = of('same');
  if (!plan.changes) return `Dữ liệu đã khớp với ${plan.title}. Không cần ghi.`;
  const kept = same ? ` ${same} ${plan.upload ? 'tab' : 'asset'} đã khớp nên không ghi lại.` : '';
  if (!plan.upload) return `Sẵn sàng ghi ${replaced} asset từ ${plan.title}.${kept} Lưu asset và thoát Play Mode trước khi ghi. App sẽ tạo bản sao lưu.`;
  return `Khi ghi vào ${plan.title}, app sẽ ${[created && `tạo ${created} tab`, replaced && `thay nội dung ${replaced} tab`].filter(Boolean).join(' và ')}.${kept}`;
}

const show = (percent, text, failed) => {
  say(text);
  if (!failed) $('bar').value = percent;
  log(failed ? text.startsWith('Đã dừng') ? 'WARNING' : 'FAIL' : 'INFO', text);
};

async function perform(name, text, work) {
  if (task.busy) return;
  await saving;
  operation = name;
  say(text);
  log('INFO', text);
  await run(work, show);
  operation = '';
  await refresh();
}

const preview = () => { invalidate(); renderPlan(); return perform('preview', 'Đang xác định bảng tính và ghép các tab…', async () => {
  keep(await api.Preview());
  log('SUCCESS', `Đã xem trước ${plan.pairs.length} cặp · ${plan.title}`);
  for (const pair of plan.pairs) log(pair.warnings.length ? 'WARNING' : 'INFO', [plan.upload ? `${pair.asset} → ${pair.tab}` : `${pair.tab} → ${pair.asset}`, pair.summary, ...pair.warnings].join(' · '));
  say(intent());
}); };

const apply = () => perform('apply', 'Đang ghi dữ liệu đã xem trước…', async () => {
  const result = await api.Apply();
  if (result.failed) {
    if (result.stale) invalidate();
    say(result.message + (result.stale ? '' : ` Bấm “${$('apply').textContent}” để thử lại.`));
    log(result.message.startsWith('Đã dừng') ? 'WARNING' : 'FAIL', result.message);
    return;
  }
  plan.done = true;
  keep(plan, result.backup);
  say(result.message);
  log('SUCCESS', result.message);
});

let lookup = 0;
async function title() {
  const mine = ++lookup, link = state.settings.sheet_url;
  $('sheetInfo').title = '';
  $('sheetInfo').textContent = !link ? '' : $('openSheet').disabled ? 'Link Google Sheet chưa hợp lệ.' : 'Đang đọc tên bảng tính…';
  if (!link || $('openSheet').disabled) return;
  let text, detail = '';
  try { text = 'Tên bảng tính: ' + await api.SheetTitle(link); }
  catch (error) { text = 'Chưa đọc được tên bảng tính. Kiểm tra đăng nhập, quyền truy cập và kết nối.'; detail = reason(error); }
  if (mine === lookup) { $('sheetInfo').textContent = text; $('sheetInfo').title = detail; }
}

// ---- wiring ---------------------------------------------------------------------------

const app = {state: () => state, refresh, save, log, title};
const openers = {fixes: () => openFixes(app), marks: () => openMarks(() => refresh()), mapping: () => openMapping(app), lengths: () => openLengths(app), duplicates: () => openDuplicates(app), desc: () => openDesc(app)};
for (const item of document.querySelectorAll('[data-open]')) item.onclick = async () => {
  $('checks').open = false;
  if (task.busy) return;
  await refresh();
  const name = item.dataset.open;
  if (item.disabled || name === 'lengths' && !state.settings.unity_folder) { say('Chọn thư mục Unity chứa các locale_*.asset trước.'); $('chooseFolder').focus(); return; }
  if (name !== 'marks') log('INFO', {fixes: 'Duyệt bản sửa từ file', mapping: 'Kiểm tra mapping · Unity locale', lengths: 'Kiểm tra độ dài bản dịch', duplicates: 'Unity Locale — Kiểm tra và xóa duplicate key', desc: 'Gỡ Desc trong Unity'}[name]);
  openers[name]();
};
const menus = [$('checks'), $('files'), $('folderMenu')];
document.addEventListener('click', event => { for (const menu of menus) if (!menu.contains(event.target)) menu.open = false; });
document.addEventListener('keydown', event => {
  if (event.key === 'Escape') for (const menu of menus) menu.open = false;
  if (document.querySelector('dialog')) return;
  if (event.key === 'F1') { event.preventDefault(); openHelp(); }
  const target = event.ctrlKey && {o: 'chooseFolder', l: 'link'}[event.key.toLowerCase()];
  if (target) { event.preventDefault(); $(target).focus(); }
});
let typed;
const setLink = () => { clearTimeout(typed); if ($('link').value.trim() !== state.settings.sheet_url) { forget(); save(() => api.SetSheet($('link').value)).then(title); } };
$('link').oninput = () => { clearTimeout(typed); typed = setTimeout(setLink, 350); };
$('link').onchange = setLink;
$('chooseFolder').onclick = () => save(() => api.ChooseFolder());
$('clearFolder').onclick = () => { $('folderMenu').open = false; save(() => api.SetFolder('')); };
$('rescan').onclick = () => refresh();
$('openSheet').onclick = () => saving.then(() => api.OpenSheet()).catch(error => log('FAIL', reason(error)));
$('backup').onclick = () => api.OpenTransferBackup().catch(error => log('FAIL', reason(error)));
for (const input of document.querySelectorAll('input[name=direction]')) input.onchange = () => save(() => api.SetDirection(input.value));
$('preview').onclick = preview;
$('apply').onclick = apply;
$('stop').onclick = () => {
  $('stop').disabled = true;
  say(upload() && operation === 'apply' ? 'Đang dừng. Nếu đã gửi gói ghi, app sẽ chờ gói hiện tại kết thúc.' : 'Đang dừng…');
  log('WARNING', 'Đã yêu cầu dừng tác vụ.');
  api.Stop();
};
$('openHelp').onclick = openHelp;
$('openSettings').onclick = () => openSettings(app, false);
$('sheetSettings').onclick = () => openSettings(app, true);
$('toggleLog').onclick = () => { const on = $('log').hidden; expandLog(on); api.SetLogExpanded(on); };
$('clearLog').onclick = () => { $('log').replaceChildren(); latest('INFO', ''); };
$('logHandle').onpointerdown = event => {
  if ($('log').hidden) return;
  const from = $('logCard').getBoundingClientRect().height, room = innerHeight - document.querySelector('.flow').getBoundingClientRect().top - 232;
  drag(event, $('logHandle'), move => { $('logCard').style.height = Math.max(140, Math.min(room, from - move.y)) + 'px'; });
};

window.runtime.EventsOn('progress', ({percent, text}) => task.onProgress?.(percent, text));
window.runtime.EventsOn('log', ({level, text}) => log(levels[level] ?? 'INFO', text));

await refresh();
expandLog(state.settings.ui_log_expanded);
log('INFO', 'Sẵn sàng. Chọn thư mục Unity locale và chiều chuyển.');
title();
// Notice files added, removed or renamed in the Unity folder.
setInterval(async () => { if (!task.busy && state.settings.unity_folder && !document.hidden) { const next = await api.State(); if (!task.busy && JSON.stringify(next) !== JSON.stringify(state)) refresh(next); } }, 3000);
if (state.settings.auto_check_updates) setTimeout(async () => {
  const release = await api.CheckUpdate().catch(() => null);
  if (!release?.newer) return;
  log('WARNING', `Có bản cập nhật v${release.version}. Mở Cài đặt → Cập nhật để tải và cài đặt.`);
  $('openSettings').title = `Có bản cập nhật v${release.version}`;
}, 1800);
