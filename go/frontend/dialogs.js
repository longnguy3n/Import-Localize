import {$, api, ask, bar, baseName, button, dialog, el, fieldDiff, findKey, grid, grow, icon, iconButton, later, onBusy, option, reason, run, Selection, splitter, task, virtual} from './core.js';

const searchBox = placeholder => el('input', {type: 'search', placeholder, title: placeholder.replace('…', '') + ' (Ctrl+F)'});
const check = (text, onchange) => { const box = el('input', {type: 'checkbox', onchange}); return el('label', {class: 'check'}, box, ' ', text); };
const emptyText = (...children) => el('div', {class: 'empty'}, ...children);

// ---- changes of one tab or asset ------------------------------------------------

const labels = {added: 'Thêm', removed: 'Xóa', changed: 'Sửa', unchanged: 'Giữ'};

function renderChange(change, full) {
  const before = change.before ?? [], after = change.after ?? [], out = [el('h3', {}, change.key)], many = Math.max(before.length, after.length) > 1;
  for (let i = 0; i < Math.max(before.length, after.length); i++) {
    if (many) out.push(el('h4', {}, `Bản ghi ${i + 1}`));
    const old = new Map(before[i]?.map(c => [c.name, c.text])), fresh = new Map(after[i]?.map(c => [c.name, c.text]));
    for (const name of new Set([...old.keys(), ...fresh.keys()])) {
      if (old.get(name) === fresh.get(name) && change.status === 'changed' && !full) continue;
      out.push(el('p', {}, el('b', {}, name)), fieldDiff(old.get(name), fresh.get(name), full));
    }
  }
  return out;
}

export function openChanges(index, source, target, stats, status) {
  const filter = el('select', {'aria-label': 'Loại thay đổi'}, option('', 'Các thay đổi'),
    [['added', stats.added], ['removed', stats.removed], ['changed', stats.updated], ['unchanged', stats.unchanged]].map(([code, count]) => option(code, `${labels[code]} (${count})`)));
  filter.value = status;
  const search = searchBox('Tìm key…'), viewer = el('div', {class: 'viewer scroll', tabIndex: 0});
  const show = () => {
    const item = keys.item(selection.current);
    if (item) viewer.replaceChildren(...renderChange(item, full.firstChild.checked));
  };
  const selection = new Selection(() => {
    if (selection.rows.size > 1) { selection.rows = new Set([selection.current]); }
    keys.redraw(); show();
  });
  const full = check('Hiện toàn văn', show);
  const keys = virtual('', null, null, offset => api.PairChanges(index, {status: filter.value, query: search.value, offset}),
    item => [el('td', {class: 'one', title: item.key}, el('span', {class: 'kind ' + item.status}, labels[item.status]), ' ', item.key)], selection);
  const refresh = async () => {
    let page;
    try { page = await keys.refresh(); } catch (error) { viewer.replaceChildren(reason(error)); return; }
    if (page?.total) selection.only(0);
    else if (page) viewer.replaceChildren('Không có key phù hợp với bộ lọc.');
  };
  filter.onchange = refresh; search.oninput = later(refresh);
  const node = dialog('Chi tiết thay đổi', [900, 540], close => [
    bar(el('span', {class: 'grow'}, `${source} → ${target}`), el('b', {class: 'bad'}, '− Đích hiện tại'), el('b', {class: 'good'}, '+ Sau khi ghi')),
    bar(filter, search, full), splitter(keys, viewer, 300, false), bar(grow(), button('Đóng', close))]);
  findKey(node, search);
  refresh();
}

// ---- fixes from a file ----------------------------------------------------------

const fixStates = {added: 'Thêm', removed: 'Xóa', changed: 'Sửa', unchanged: 'Đã đúng', error: 'Không ghi được'};

const fixGuide = path => `Khi sửa bản dịch, không sửa trực tiếp file .asset hay Google Sheet. Hãy xuất toàn bộ bản sửa vào một file để tôi duyệt trong app Import Localize:
${path}

Định dạng: CSV UTF-8, dòng đầu là tiêu đề, mỗi dòng là một key của một ngôn ngữ:
language,term,action,english,current,new,reason

- language: mã trong tên file locale_<mã>.asset, ví dụ vi, pt-BR, zh-CN.
- term: key giữ nguyên từng ký tự.
- action: change (sửa), add (thêm key mới) hoặc delete (xóa key khỏi ngôn ngữ đó).
- english: câu tiếng Anh gốc, để đối chiếu placeholder.
- current: chép nguyên văn bản dịch hiện có trong asset; để trống khi thêm hoặc xóa.
- new: toàn bộ câu sau khi sửa, không chỉ phần thay đổi. Để trống khi xóa.
- reason: lý do ngắn gọn bằng tiếng Việt.

Mỗi cặp language và term chỉ có một dòng. Dùng thư viện CSV để ghi, vì nội dung có dấu phẩy, dấu nháy và xuống dòng thật. Ghi ra file tạm rồi đổi tên thành file trên, và thay cả file mỗi lần xuất.`;

export function openFixes(app) {
  const s = app.state();
  const path = el('input', {type: 'text', class: 'grow', spellcheck: false, 'aria-label': 'File bản sửa'});
  const pick = button('Chọn file…', () => use(api.ChooseFixFile())), copy = button('Sao chép hướng dẫn cho Claude', async () => {
    await window.runtime.ClipboardSetText(fixGuide(path.value));
    say('Đã sao chép hướng dẫn. Dán vào đoạn chat review để nó xuất bản sửa ra đúng file này.');
  });
  copy.title = 'Hướng dẫn định dạng và đường dẫn file để đoạn chat xuất bản sửa thay vì sửa trực tiếp.';
  const target = (value, text) => el('label', {}, el('input', {type: 'radio', name: 'fixTarget', value, checked: value === (s.files.length ? 'unity' : 'sheet'), onchange: () => compare()}), el('span', {}, text));
  const targets = el('div', {class: 'segments', role: 'radiogroup', 'aria-label': 'Nơi áp dụng'}, target('unity', 'Unity'), target('sheet', 'Google Sheet'));
  const toSheet = () => targets.querySelector('input:checked').value === 'sheet';
  const status = el('p', {role: 'status', class: 'pre'}), meter = el('progress', {max: 100, hidden: true});
  const kind = el('select', {'aria-label': 'Loại bản sửa'}), language = el('select', {'aria-label': 'Ngôn ngữ'}), search = searchBox('Tìm key, nội dung hoặc lý do…');
  const viewer = el('div', {class: 'viewer scroll', tabIndex: 0}), full = check('Hiện toàn văn', () => show());
  let ready = false, stamp, accepted = 0, places = 0, leaving = false;
  const say = text => { status.textContent = text; };
  const filter = offset => ({status: kind.value, locale: language.value, query: search.value, offset});
  const selection = new Selection(() => {
    if (selection.rows.size > 1) selection.rows = new Set([selection.current]);
    list.redraw(); show();
  });
  const list = virtual('fixes', ['Áp dụng', 'Thay đổi', 'Ngôn ngữ', 'Key', 'Cần xem', 'Lý do sửa'], [84, 118, 90, 270, 230, 200], async offset => {
    const page = await api.Fixes(filter(offset));
    accepted = page.counts.accepted ?? 0; places = page.counts.places ?? 0;
    return page;
  }, item => {
    const usable = item.status !== 'error' && item.status !== 'unchanged';
    const box = el('input', {type: 'checkbox', checked: item.accepted, disabled: !usable || task.busy, tabIndex: -1, 'aria-label': 'Áp dụng ' + item.key, onclick: event => { event.stopPropagation(); accept(() => api.AcceptFix(item.index, box.checked)); }});
    const color = {error: 'removed', added: 'added', removed: 'removed', changed: 'changed', unchanged: 'unchanged'}[item.status];
    return [el('td', {class: 'one tick'}, box), el('td', {class: 'one fill ' + color}, fixStates[item.status]), ...[item.language, item.key].map(text => el('td', {class: 'one', title: text}, text)),
      el('td', {class: 'one' + (item.warning ? ' fill review' : ''), title: item.note}, item.note), el('td', {class: 'one', title: item.reason}, item.reason)];
  }, selection);
  const pressed = list.onkeydown;
  list.onkeydown = event => {
    const item = list.item(selection.current);
    if (event.key === ' ' && item) { event.preventDefault(); accept(() => api.AcceptFix(item.index, !item.accepted)); } else pressed(event);
  };
  const show = () => {
    const item = list.item(selection.current);
    if (!item) return;
    const out = [el('h3', {}, `${item.language} · ${item.key}`)];
    if (item.note) out.push(el('p', {class: item.status === 'error' ? 'bad' : item.warning ? 'waiting' : 'muted'}, item.note));
    if (item.reason) out.push(el('p', {}, 'Lý do sửa: ' + item.reason));
    if (item.before !== null || item.after !== null) out.push(fieldDiff(item.before ?? undefined, item.status === 'removed' ? undefined : item.after ?? undefined, full.firstChild.checked));
    if (item.based !== null) out.push(el('p', {}, el('b', {}, 'Nội dung mà bản sửa dựa vào')), el('p', {class: 'pre'}, item.based || '[Trống]'));
    if (item.english) out.push(el('p', {}, el('b', {}, 'Tiếng Anh')), el('p', {class: 'pre'}, item.english));
    viewer.replaceChildren(...out);
  };
  const controls = () => {
    const busy = task.busy;
    for (const control of [path, pick, again, closeButton, ...targets.querySelectorAll('input')]) control.disabled = busy;
    for (const control of [kind, language, search, tickAll, untickAll]) control.disabled = busy || !ready;
    stop.hidden = meter.hidden = !busy;
    apply.disabled = busy || !ready || !accepted;
    apply.textContent = `${toSheet() ? 'Ghi lên Sheet' : 'Ghi vào Unity'} (${accepted})`;
  };
  const refresh = async keep => {
    if (!ready) return;
    const row = selection.current, page = await list.refresh(keep);
    if (!page) return;
    if (!keep || row >= page.total) { if (page.total) selection.only(0); else viewer.replaceChildren('Không có bản sửa phù hợp với bộ lọc.'); } else show();
    controls();
  };
  const accept = async change => {
    try { await change(); } catch (error) { say(reason(error)); }
    await refresh(true);
  };
  const progress = (percent, text, failed) => { meter.value = percent; say(text); if (failed) app.log(text.startsWith('Đã dừng') ? 'WARNING' : 'FAIL', text); };
  const clear = text => { ready = false; accepted = 0; list.hidden = viewer.hidden = true; empty.hidden = false; empty.textContent = text; controls(); };
  const compare = async done => {
    if (task.busy) return;
    const source = await api.FixFile();
    stamp = source.stamp; path.value = source.path;
    if (!stamp) { clear('Chưa có file bản sửa. App sẽ tự đối chiếu khi file xuất hiện ở đường dẫn trên.'); say(done || ''); return; }
    ready = false;
    const chosen = kind.value, code = language.value, sheet = toSheet();
    const ok = await run(async () => {
      say('Đang đọc file bản sửa và nơi áp dụng…');
      const view = await api.CompareFixes(sheet), n = view.counts;
      kind.replaceChildren(option('', 'Tất cả bản sửa'), ...Object.entries({...fixStates, warning: 'Cần xem lại'}).filter(([name]) => n[name]).map(([name, text]) => option(name, `${text} (${n[name]})`)), option('accepted', 'Đang chọn'));
      language.replaceChildren(option('', 'Tất cả ngôn ngữ'), ...view.languages.map(name => option(name, name)));
      for (const [select, value] of [[kind, chosen], [language, code]]) { select.value = value; if (select.selectedIndex < 0) select.value = ''; }
      const counts = Object.entries(fixStates).filter(([name]) => n[name]).map(([name, text]) => `${text} ${n[name]}`).join(' · ');
      const text = `${counts}${n.warning ? ` · ${n.warning} mục cần xem lại nên chưa được chọn` : ''}`;
      app.log(n.warning || n.error ? 'WARNING' : 'INFO', `Đối chiếu ${baseName(source.path)} với ${view.title}: ${text}`);
      say(done ? `${done}\n${text}` : text);
      ready = true;
    }, progress);
    if (!ok) { clear('Chưa đối chiếu được bản sửa.'); return; }
    list.hidden = viewer.hidden = false; empty.hidden = true;
    await refresh();
  };
  const use = async change => {
    try { const source = await change; path.value = source.path; } catch (error) { say(reason(error)); return; }
    await compare();
  };
  const write = async () => {
    const place = toSheet() ? `${places} tab upload trên Google Sheet` : `${places} asset Unity`;
    if (await ask('Áp dụng bản sửa', `Ghi ${accepted} bản sửa đã chọn vào ${place}?\n\n${toSheet() ? 'App chỉ sửa các ô và dòng đã chọn. Sau đó chạy DG Dịch → Đồng bộ trên Sheet.' : 'Lưu asset và thoát Play Mode trước. App sẽ tạo bản sao lưu.'}`, ['Ghi', 'Hủy'], 1) !== 0) return;
    let result;
    const ok = await run(async () => { say('Đang ghi bản sửa…'); result = await api.ApplyFixes(); }, progress);
    if (!ok) return;
    app.log(result.failed ? 'FAIL' : 'SUCCESS', result.message);
    backup.hidden = !result.backup;
    if (result.failed && !result.stale) { say(result.message); return; }
    await compare(result.message);
  };
  const again = button('Đối chiếu lại', () => compare()), stop = button('Dừng', () => api.Stop(), 'danger');
  const tickAll = button('Chọn tất cả đang hiện', () => accept(() => api.AcceptFixes(filter(0), true))), untickAll = button('Bỏ chọn đang hiện', () => accept(() => api.AcceptFixes(filter(0), false)));
  const backup = button('Mở bản sao lưu', () => api.OpenBackup().catch(error => say(reason(error)))), apply = button('', write, 'primary');
  backup.hidden = true;
  const empty = emptyText();
  let closeButton;
  path.onchange = () => use(api.SetFixFile(path.value));
  kind.onchange = language.onchange = () => refresh();
  search.oninput = later(() => refresh());
  const quiet = onBusy(on => { controls(); if (!on && leaving) node.close(); });
  const area = splitter(list, viewer, 250);
  area.append(empty);
  const node = dialog('Duyệt bản sửa từ file', [1040, 680], close => [
    bar('File', path, pick, copy), bar('Áp dụng vào', targets, again, stop), status, meter, bar(kind, language, search, full), area,
    bar(tickAll, untickAll, grow(), backup, apply, closeButton = button('Đóng', close))],
  {closing: () => { if (task.busy) { leaving = true; api.Stop(); } return !task.busy; }, closed: () => { quiet(); clearInterval(watch); app.refresh(); }});
  findKey(node, search);
  // The chat replaces the file when it has new proposals.
  const watch = setInterval(async () => {
    if (task.busy || document.querySelectorAll('dialog').length > 1 || document.activeElement === path) return;
    const now = await api.FixFile();
    if (now.stamp !== stamp && !task.busy) compare('File bản sửa vừa thay đổi, app đã đối chiếu lại.');
  }, 1500);
  compare();
}

// ---- pending marks ----------------------------------------------------------------

export function openMarks(changed) {
  const search = searchBox('Tìm theo key, ngôn ngữ hoặc loại dấu…'), status = el('p');
  let marks = [], shown = [];
  const selection = new Selection(() => { list.redraw(); buttons(); });
  const list = virtual('marks', ['Key', 'Ngôn ngữ', 'Loại dấu'], [400, 95, 135], async offset => ({total: shown.length, items: shown.slice(offset, offset + 200)}),
    m => [m.key, m.locale, m.reason].map(text => el('td', {class: 'one', title: text}, text)), selection);
  const buttons = () => { removeChosen.disabled = !selection.rows.size; removeShown.disabled = !shown.length; };
  const filter = async () => {
    const query = search.value.trim().toLocaleLowerCase('vi');
    shown = marks.filter(m => [m.key, m.locale, m.reason].some(text => text.toLocaleLowerCase('vi').includes(query)));
    status.textContent = marks.length ? `Đang hiện ${shown.length} / ${marks.length} dấu Desc` : 'Không còn dấu Desc chờ xuất.';
    await list.refresh();
    buttons();
  };
  const remove = async items => {
    try { marks = await api.RemoveMarks(items) ?? []; } catch (error) { status.textContent = reason(error); return; }
    await filter();
    changed();
  };
  const removeChosen = button('Gỡ dấu đã chọn', () => remove([...selection.rows].map(i => shown[i])));
  const removeShown = button('Gỡ tất cả đang hiện', async () => {
    if (await ask('Gỡ dấu Desc', `Gỡ ${shown.length} dấu đang hiện khỏi bản xuất của Sheet này?`, ['Có', 'Không'], 1) === 0) remove(shown);
  });
  search.oninput = filter;
  const node = dialog('Dấu Desc chờ xuất', [680, 460], close => [el('p', {}, 'Các dấu đã chọn để thêm vào Desc khi xuất dữ liệu cho Sheet hiện tại.'), search, list, status,
    bar(removeChosen, removeShown, grow(), button('Đóng', close))]);
  findKey(node, search);
  api.Marks().then(value => { marks = value ?? []; filter(); });
}

// ---- length check -------------------------------------------------------------------

const levels = {red: 'Quá dài', yellow: 'Dài vừa', green: 'Vừa hoặc ngắn hơn', unknown: 'Chưa so được'};
const levelColors = {red: 'removed', yellow: 'changed', green: 'added', unknown: 'unchanged'};

export function openLengths(app) {
  const limit = el('input', {type: 'number', min: 101, max: 1000, value: 130, 'aria-label': 'Ngưỡng độ dài so với tiếng Anh'});
  const level = el('select', {'aria-label': 'Mức độ'}, option('', 'Tất cả mức độ'), Object.entries(levels).map(([code, name]) => option(code, name)));
  const language = el('select', {'aria-label': 'Ngôn ngữ'}, option('', 'Tất cả ngôn ngữ'));
  const search = searchBox('Tìm key hoặc nội dung…'), status = el('p', {role: 'status', class: 'pre'});
  let ready = false, total = 0, turn = 0;
  const bound = () => Math.min(1000, Math.max(101, Math.round(Number(limit.value)) || 130));
  const filter = offset => ({status: level.value, locale: language.value, query: search.value, limit: bound(), offset});
  const selection = new Selection(() => { list.redraw(); actions(); });
  const list = virtual('lengths', ['Mức độ', 'Key', 'Ngôn ngữ', 'Ký tự EN', 'Ký tự dịch', '% so với EN', 'Tiếng Anh', 'Bản dịch', 'Desc chờ xuất'], [150, 185, 84, 76, 78, 92, 210, 210, 115],
    offset => api.Lengths(filter(offset)), row => {
      const tip = `${row.key} · ${row.locale}\n${row.problem || levels[row.level]}\n\nEN\n${row.english}\n\n${row.locale}\n${row.translation}`;
      const values = [row.problem || levels[row.level], row.key, row.locale, row.original, row.translated, row.problem ? '—' : (100 * row.translated / row.original).toFixed(1) + '%', row.english, row.translation, row.marked ? 'Text length' : ''];
      return values.map((value, i) => el('td', {class: 'one' + (i ? '' : ' fill ' + levelColors[row.level]), title: tip}, String(value)));
    }, selection);
  const actions = later(async () => {
    const mine = ++turn;
    select.disabled = !total;
    const [add, remove] = selection.rows.size && !task.busy ? await api.LengthActions(filter(0), selection.ranges()) : [false, false];
    if (mine === turn) { mark.disabled = !add; unmark.disabled = !remove; }
  }, 0);
  const show = async () => {
    if (!ready) return;
    const page = await list.refresh();
    if (!page) return;
    total = page.total;
    status.textContent = Object.entries(levels).map(([code, name]) => `${name} ${page.counts[code]}`).join(' · ') + ` · Đang hiện ${total} dòng`;
    actions();
  };
  const set = async on => {
    try {
      const count = await api.MarkLengths(filter(0), selection.ranges(), on);
      await list.refresh(true);
      status.textContent = `${on ? 'Đã thêm' : 'Đã gỡ'} ${count} dấu Text length cho bản xuất.`;
    } catch (error) { status.textContent = reason(error); }
    actions();
    app.refresh();
  };
  const scan = () => run(async () => {
    ready = false;
    status.textContent = 'Đang đọc asset Unity…';
    const count = await api.CheckLengths(bound()), before = language.value;
    language.replaceChildren(option('', 'Tất cả ngôn ngữ'), ...(await api.LengthLocales()).map(code => option(code, code)));
    language.value = before;
    if (language.selectedIndex < 0) language.value = '';
    ready = true;
    await show();
    app.log('INFO', `Đã kiểm tra độ dài ${count} cặp key/ngôn ngữ.`);
  }, (_, text, failed) => { status.textContent = text; if (failed) app.log('WARNING', text); });
  const again = button('Kiểm tra lại', scan), select = button('Chọn tất cả đang hiện', () => selection.all());
  const mark = button('Đánh dấu Desc', () => set(true)), unmark = button('Gỡ dấu độ dài', () => set(false));
  mark.title = 'Thêm Text length cho dòng đỏ hoặc vàng đã chọn khi ghi lên Sheet.';
  select.disabled = mark.disabled = unmark.disabled = true;
  level.onchange = language.onchange = show;
  limit.oninput = search.oninput = later(show);
  let leaving = false;
  const quiet = onBusy(on => { again.disabled = on; if (!on && leaving) node.close(); });
  const node = dialog('Kiểm tra độ dài bản dịch', [1120, 650], close => [
    bar(el('span', {}, 'Xanh ≤ 100% EN   ·   Vàng đến ngưỡng đỏ   ·   Đỏ khi vượt'), limit, '% EN', grow(), again),
    el('p', {}, 'So số ký tự theo cùng key. App bỏ qua thẻ định dạng thông dụng và tính mỗi placeholder như {0} là một ký tự.'),
    bar(level, language, search), status, list, bar(select, mark, unmark, grow(), button('Đóng', close))],
  {closing: () => { if (task.busy) { leaving = true; api.Stop(); } return !task.busy; }, closed: () => { quiet(); app.refresh(); }});
  findKey(node, search);
  scan();
}

// ---- mapping check --------------------------------------------------------------------

export function openMapping(app) {
  const state = app.state(), names = state.files;
  const path = el('input', {type: 'text', value: state.mapping, spellcheck: false}), pick = button('Chọn mapping.json…', async () => {
    const next = await app.save(() => api.ChooseMapping());
    if (next && next.mapping !== path.value) { path.value = next.mapping; invalidate(); }
  });
  const summary = el('span', {class: 'muted'}), status = el('p', {role: 'status', class: 'pre'}), meter = el('progress', {max: 100, hidden: true});
  const kind = el('select', {'aria-label': 'Loại phát hiện'}, option('', 'Tất cả phát hiện'), option('wrong', 'Sai mapping'), option('review', 'Cần xem ngữ cảnh'));
  const search = searchBox('Tìm key, thuật ngữ hoặc nội dung…');
  const chosen = new Set();
  let report = null, order = [], loaded = [], file = '', focus = false, turn = 0, filesTable, issuesTable;
  const say = text => { status.textContent = text; focusStatus.textContent = text; };

  const source = button('Nguồn kiểm tra', () => expand(sources.hidden), 'fold');
  const expand = on => { sources.hidden = !on; source.setAttribute('aria-expanded', on); };
  const sources = bar('Mapping', path, pick);
  path.classList.add('grow');
  const scanButton = button('Kiểm tra mapping', () => scan(), 'primary'), stopButton = button('Dừng', () => stop(), 'danger');
  const setup = el('div', {class: 'stack'}, el('p', {class: 'muted'}, 'Chọn key để đánh dấu Wrong mapping trong Desc khi ghi lên Sheet.'), bar(source, summary, grow(), stopButton, scanButton), sources, status, meter);
  const fit = button('Căn lại cột', () => { filesTable?.reset(); issuesTable?.reset(); }), zoom = button('Phóng to bảng', () => toggleFocus());
  zoom.title = 'Toàn màn hình riêng vùng đối chiếu; Esc để trở lại.';
  const selectShown = button('Chọn tất cả đang hiện', () => { order.forEach(key => chosen.add(key)); selected(); }), clear = button('Bỏ chọn hết', () => { chosen.clear(); selected(); });
  selectShown.title = 'Chọn các key đang hiển thị. Giữ Ctrl/Shift hoặc dùng ô tick để chọn từng nhóm.';
  const count = el('span', {class: 'grow'}), focusStop = button('Dừng kiểm tra', () => stop(), 'danger');
  const unmark = button('Gỡ dấu Desc', () => set(false)), mark = button('', () => set(true), 'primary');
  mark.title = 'Thêm Wrong mapping cho tất cả ngôn ngữ có phát hiện ở các key đã chọn.';
  const focusStatus = el('p', {class: 'pre', hidden: true});
  const files = el('div', {class: 'list scroll'}), results = el('div', {class: 'list scroll', tabIndex: 0, title: 'Bấm đúp vào một key để xem chi tiết đối chiếu.'});
  const detail = el('div', {class: 'viewer scroll detail', hidden: true});
  const showAll = button('Hiện tất cả file', () => { file = ''; renderFiles(); filter(); }), pending = button('', () => openMarks(async () => { await app.refresh(); filter(true); }));
  showAll.title = 'Bỏ bộ lọc file được chọn trong bảng tổng hợp phía trên.';

  const controls = () => {
    const on = task.busy;
    for (const control of [pick, path, source, zoom, unmark, mark, clear, selectShown, pending, closeButton]) control.disabled = on;
    scanButton.disabled = on || !app.state().files.length;
    stopButton.hidden = !on; focusStop.hidden = !on || !focus; meter.hidden = !on;
    selectShown.disabled ||= !order.length; clear.disabled ||= !chosen.size;
    mark.disabled = unmark.disabled = on || !report || !chosen.size;
    const hidden = [...chosen].filter(key => !order.includes(key)).length;
    count.textContent = `Đã chọn ${chosen.size} key` + (hidden ? ` · ${hidden} đang ẩn bởi bộ lọc` : '');
    mark.textContent = `Đánh dấu Desc (${chosen.size})`;
    pending.textContent = `Dấu Desc chờ xuất (${app.state().marks})…`;
    summary.textContent = `${names.length} asset · ${path.value ? baseName(path.value) : 'chưa chọn mapping'}`;
  };
  const renderFiles = () => {
    const rows = report?.files ?? names.map(name => ({name, path: name}));
    const old = files.scrollTop;
    files.replaceChildren(filesTable = grid('mapping-files', ['Tệp nguồn (bấm để lọc)', 'Sai mapping', 'Cần xem ngữ cảnh', 'Đọc dữ liệu'], el('tbody', {}, rows.map(f =>
      el('tr', {class: f.name === file ? 'chosen' : '', onclick: () => { file = f.name === file ? '' : f.name; renderFiles(); filter(); }},
        el('td', {class: 'one', title: f.path}, f.name), [report ? f.wrong : '', report ? f.review : '', report ? f.error || 'Đã đọc' : ''].map(text => el('td', {class: 'one'}, String(text)))))), [195, 122, 160, 540]));
    files.scrollTop = old;
  };
  const invalidate = () => {
    report = null; order = []; loaded = []; chosen.clear(); file = '';
    renderFiles();
    results.replaceChildren(emptyText('Chưa có kết quả kiểm tra mapping.'));
    detail.hidden = true;
    say(names.length ? 'Bấm Kiểm tra mapping để đối chiếu dữ liệu.' : 'Chọn Thư mục Unity locale trên màn hình chính để bắt đầu.');
    controls();
  };
  const criteria = offset => ({status: kind.value, file, query: search.value, offset});
  const filter = async keep => {
    if (!report) return;
    const mine = ++turn, at = [results.scrollLeft, results.scrollTop];
    const [keys, page] = await Promise.all([api.MappingKeys(criteria(0)), api.Mapping(criteria(0))]);
    if (mine !== turn) return;
    order = keys; loaded = page.items;
    while (keep && loaded.length < order.length && results.scrollTop + results.clientHeight > results.scrollHeight * loaded.length / order.length) loaded.push(...(await api.Mapping(criteria(loaded.length))).items);
    const failed = report.files.some(f => f.error);
    if (order.length) renderIssues();
    else if (report.keys) results.replaceChildren(emptyText('Không có key khớp bộ lọc hiện tại.', button('Hiện tất cả phát hiện', () => { file = ''; kind.value = ''; search.value = ''; renderFiles(); filter(); search.focus(); })));
    else results.replaceChildren(emptyText(failed ? 'Chưa có phát hiện. Xem lỗi đọc file trong bảng tổng hợp.' : 'Không có phát hiện mapping trong dữ liệu đã kiểm tra.'));
    [results.scrollLeft, results.scrollTop] = keep ? at : [0, 0];
    selected();
  };
  const cell = refs => refs?.length === 1 ? refs[0].text || '[Ô trống]' : refs?.length ? refs.map(r => `${r.locale} · Term ${r.position}\n${r.text || '[Ô trống]'}`).join('\n\n') : null;
  const issueRow = (item, i) => {
    const fill = issues => !issues.length ? '' : issues.some(x => x.status === 'wrong') ? ' fill wrong' : ' fill review';
    const box = el('input', {type: 'checkbox', tabIndex: -1});
    const reasons = [...new Set(item.issues.map(x => `${x.locale}: ${x.expected || '[Cần ngữ cảnh]'} — ${x.reason}`))].join('\n');
    const row = el('tr', {onclick: event => {
      if (event.target.cellIndex === 0 || event.target === box) { chosen.has(item.key) ? chosen.delete(item.key) : chosen.add(item.key); current = i; }
      else if (event.shiftKey && current >= 0) { order.forEach(key => chosen.delete(key)); for (let n = Math.min(current, i); n <= Math.max(current, i); n++) chosen.add(order[n]); }
      else if (event.ctrlKey) { chosen.has(item.key) ? chosen.delete(item.key) : chosen.add(item.key); current = i; }
      else { order.forEach(key => chosen.delete(key)); chosen.add(item.key); current = i; }
      selected();
    }, onmousedown: event => { if (event.shiftKey) event.preventDefault(); }, ondblclick: event => { if (event.target.cellIndex) openComparison(item); }},
    el('td', {class: 'tick'}, box), el('td', {class: 'text' + fill(item.issues)}, item.status === 'wrong' ? 'Sai mapping' : 'Cần xem ngữ cảnh'), el('td', {class: 'text'}, item.key),
    el('td', {class: 'text', title: markText(item)}, item.marked.join(', ') || '—'),
    report.files.map((f, n) => el('td', {class: 'text' + fill(item.issues.filter(x => x.file === f.name)), title: f.path}, cell(item.refs[n]) ?? (f.error ? '[Không đọc được file]' : '[Không có key trong file]'))),
    el('td', {class: 'text'}, reasons));
    row.box = box; row.key = item.key;
    return row;
  };
  let current = -1, body;
  const renderIssues = () => {
    current = -1;
    body = el('tbody', {}, loaded.map(issueRow));
    results.replaceChildren(issuesTable = grid('mapping', ['Chọn', 'Trạng thái', 'Key', 'Desc khi xuất', ...report.files.map(f => f.name), 'Mapping chuẩn / Lý do'], body, [60, 130, 200, 130, ...report.files.map(() => 190), 480]));
  };
  let loading = false;
  results.onscroll = async () => {
    if (loading || !report || loaded.length >= order.length || results.scrollTop + results.clientHeight * 3 < results.scrollHeight) return;
    loading = true;
    const mine = turn, page = await api.Mapping(criteria(loaded.length));
    if (mine === turn) { const from = loaded.length; loaded.push(...page.items); body.append(...page.items.map((item, i) => issueRow(item, from + i))); selected(); }
    loading = false;
  };
  results.onwheel = event => { if (event.shiftKey && event.deltaY) { event.preventDefault(); results.scrollLeft += event.deltaY; } };
  results.onkeydown = event => {
    if (event.ctrlKey && event.key.toLowerCase() === 'a') { event.preventDefault(); selectShown.click(); }
    const step = {ArrowDown: 1, ArrowUp: -1}[event.key];
    if (step && loaded.length) {
      event.preventDefault();
      current = Math.min(loaded.length - 1, Math.max(0, current + step));
      order.forEach(key => chosen.delete(key)); chosen.add(order[current]);
      body.children[current].scrollIntoView({block: 'nearest'});
      selected();
    }
  };
  const selected = () => {
    for (const row of body?.children ?? []) { row.box.checked = chosen.has(row.key); row.className = row.box.checked ? 'chosen' : ''; }
    const item = loaded.find(x => chosen.has(x.key));
    detail.replaceChildren(...(item ? comparison(item, false) : []));
    detail.hidden = !item || focus;
    controls();
  };
  const markText = item => item.marked.length ? `Desc khi xuất: Wrong mapping (${item.marked.join(', ')})` : 'Chưa đánh dấu Wrong mapping.';
  const comparison = (item, full) => {
    const out = [];
    for (const issue of item.issues) {
      out.push(el('b', {}, `${issue.locale} · ${issue.file} · Term ${issue.position}`), el('p', {}, issue.reason));
      if (issue.whole) out.push(el('p', {}, '− Nhãn hiện tại / + Mapping chuẩn'), fieldDiff(issue.actual, issue.expected, full));
      else out.push(el('p', {}, 'Mapping chuẩn: ' + issue.expected));
    }
    const lines = [`Key: ${item.key}`, markText(item)];
    report.files.forEach((f, n) => {
      lines.push(`\n${f.path} — Tham chiếu`);
      for (const r of item.refs[n] ?? []) lines.push(`${r.locale} · Term ${r.position}\n${r.text || '[Ô trống]'}`);
      if (!item.refs[n]?.length) lines.push('Không có key trong file này.');
    });
    for (const issue of item.issues) lines.push(`\n${issue.locale} · Nguồn: ${issue.source}\nHiện tại: ${issue.actual}`);
    return [...out, el('p', {class: 'pre'}, lines.join('\n'))];
  };
  const openComparison = item => {
    const view = el('div', {class: 'viewer scroll grow'}, comparison(item, false)), full = check('Hiện toàn văn', event => view.replaceChildren(...comparison(item, event.target.checked)));
    full.hidden = !item.issues.some(issue => issue.whole);
    dialog(`Đối chiếu mapping · ${item.key}`, [820, 520], close => [full, view, bar(grow(), button('Đóng', close))]);
  };
  const scan = async () => {
    if (!path.value.trim()) return say('Chọn mapping.json trước khi kiểm tra.');
    if (path.value !== app.state().mapping && !await app.save(() => api.SetMapping(path.value))) return;
    invalidate();
    results.replaceChildren(emptyText('Đang kiểm tra mapping…'));
    const ok = await run(async () => {
      say('Đang kiểm tra mapping…');
      report = await api.CheckMapping();
    }, (percent, text, failed) => { meter.value = percent; say(failed ? 'Không hoàn tất: ' + text : text); });
    if (!ok) { results.replaceChildren(emptyText('Chưa có kết quả kiểm tra mapping.')); app.log('WARNING', status.textContent); return; }
    say(`Đã kiểm tra ${report.checked} ô / ${report.files.length} file · ${report.wrongKeys} key sai mapping · ${report.reviews} cần xem ngữ cảnh · ${report.unmapped} ô chưa có mapping · ${report.files.filter(f => f.error).length} file lỗi.`);
    status.title = 'Mỗi key một dòng. Mỗi tệp nguồn một cột. Ctrl/Shift để chọn nhiều key. Shift + cuộn chuột để cuộn ngang.';
    app.log('INFO', status.textContent);
    expand(false);
    renderFiles();
    await app.refresh();
    await filter();
  };
  const stop = () => { say('Đang dừng kiểm tra…'); stopButton.disabled = true; api.Stop(); };
  const set = async on => {
    try {
      const pairs = await api.MarkMapping([...chosen], on);
      chosen.clear();
      await app.refresh();
      await filter(true);
      say(`${on ? 'Đã đánh dấu' : 'Đã gỡ dấu'} Wrong mapping cho ${pairs} cặp key/ngôn ngữ của bản xuất.`);
    } catch (error) { say(reason(error)); }
  };
  const toggleFocus = () => {
    focus = !focus;
    for (const part of [setup, files, files.nextSibling, bottom]) part.hidden = focus;
    zoom.textContent = focus ? 'Thu gọn bảng (Esc)' : 'Phóng to bảng';
    focusStatus.hidden = !focus;
    node.classList.toggle('focus', focus);
    window.runtime[focus ? 'WindowFullscreen' : 'WindowUnfullscreen']?.();
    selected();
  };
  const closeButton = button('Đóng', () => close());
  const bottom = bar(showAll, pending, grow(), closeButton);
  const quiet = onBusy(on => { stopButton.disabled = false; meter.removeAttribute('value'); controls(); });
  let close;
  const node = dialog('Kiểm tra mapping · Unity locale', [1180, 800], shut => { close = shut; return [setup, bar(kind, search, fit, zoom), bar(selectShown, clear, count, focusStop, unmark, mark), focusStatus, splitter(files, results, 170), detail, bottom]; },
    {closing: () => { if (focus) { toggleFocus(); return false; } if (task.busy) { stop(); return false; } return true; },
      closed: () => { quiet(); path.value.trim() !== app.state().mapping ? app.save(() => api.SetMapping(path.value)) : app.refresh(); }});
  kind.onchange = () => filter(); search.oninput = later(() => filter());
  path.oninput = invalidate;
  findKey(node, search);
  expand(true);
  invalidate();
  if (state.issues.length) say(state.issues.join('\n'));
}

// ---- duplicate keys ----------------------------------------------------------------------

export function openDuplicates(app) {
  const state = app.state();
  let groups = [], current = -1, ready = false;
  const choices = new Map();
  const conflict = group => group.variants.length > 1;
  const rules = el('p', {class: 'pre', hidden: true}, 'Kiểm tra key giống chính xác (phân biệt hoa/thường) trong từng file. Cùng key ở các file khác nhau không bị xóa.\nChỉ so sánh key và Languages; bỏ qua cờ New/Flags và các trường phụ. Chỉ ghi file khi bấm Xóa bản trùng; luôn sao lưu trước khi ghi.');
  const rulesButton = button('Quy tắc so sánh', () => { rules.hidden = !rules.hidden; rulesButton.setAttribute('aria-expanded', !rules.hidden); }, 'fold');
  const summary = el('p', {}, 'Chưa kiểm tra.'), status = el('p', {role: 'status', class: 'pre'}), meter = el('progress', {hidden: true});
  const list = el('div', {class: 'list scroll', tabIndex: 0}), heading = el('p'), variants = el('div', {class: 'variants'});
  const full = check('Hiện toàn văn', () => show()), keep = el('select', {class: 'grow', disabled: true, 'aria-label': 'Bản giữ lại'});
  const next = button('Key cần chọn tiếp theo', () => nextConflict()), again = button('Kiểm tra lại', () => scan());
  const backup = button('Mở bản sao lưu', () => api.OpenBackup()), apply = button('Xóa bản trùng', () => clean(), 'primary');
  backup.disabled = true;
  const label = (variant, i) => `Bản ${i + 1} · ${variant.count} bản ghi · vị trí term ${variant.positions.join(', ')}`;
  const update = () => {
    const left = groups.filter((g, i) => conflict(g) && !choices.has(i)).length;
    list.replaceChildren(grid('duplicates', ['File', 'Key trùng', 'Số bản ghi', 'Sẽ xóa', 'Bản giữ lại'], el('tbody', {}, groups.map((g, i) => {
      const total = g.variants.reduce((sum, v) => sum + v.count, 0), open = conflict(g) && !choices.has(i);
      return el('tr', {class: i === current ? 'chosen' : '', onclick: () => { if (!task.busy) select(i); }}, [g.file, g.key, total, total - 1].map(v => el('td', {class: 'one', title: String(v)}, String(v))),
        el('td', {class: 'one ' + (open ? 'waiting' : 'good')}, !conflict(g) ? 'Giống nhau · tự giữ bản đầu' : open ? 'Khác nội dung · cần chọn' : `Khác nội dung · giữ bản ${choices.get(i) + 1}`));
    })), [250, 280, 105, 90, 300]));
    apply.disabled = task.busy || !groups.length || left > 0;
    next.disabled = task.busy || !left;
    again.disabled = closeButton.disabled = task.busy;
    keep.disabled = task.busy || !groups[current] || !conflict(groups[current]);
    meter.hidden = !task.busy;
    if (ready) status.textContent = left ? `Còn ${left} key khác nội dung cần chọn bản giữ. Chưa ghi thay đổi nào.` : groups.length ? 'Đã chọn đủ. Bấm Xóa bản trùng để sao lưu và xóa các bản ghi dư.' : 'Không có duplicate key. Không cần ghi file.';
  };
  const select = i => { current = i; update(); show(); list.querySelector('.chosen')?.scrollIntoView({block: 'nearest'}); };
  // documents compares every variant with the first record.
  const documents = group => {
    const out = group.variants.map(() => []);
    group.languages.forEach((language, column) => {
      const texts = group.variants.map(v => v.texts[column]), base = texts[0];
      texts.forEach((text, i) => {
        const different = i ? text !== base : new Set(texts).size > 1;
        out[i].push(el('p', {}, el('b', {}, language), ` · ${different ? 'Có khác biệt' : 'Giống nhau'}`));
        if (!text) out[i].push(el('p', {}, el('i', {}, 'Ô trống')));
        if (!i && different) texts.slice(1).forEach((other, n) => {
          if (other === base) return;
          if (texts.length > 2) out[i].push(el('p', {}, `So với Bản ${n + 2}`));
          out[i].push(fieldDiff(base, other, full.firstChild.checked, true));
        });
        else if (full.firstChild.checked || different || texts.length === 1) out[i].push(fieldDiff(base, text, full.firstChild.checked));
      });
    });
    return out;
  };
  const show = () => {
    const group = groups[current];
    if (!group) { heading.textContent = 'Chọn một key để xem đầy đủ các bản ghi.'; keep.replaceChildren(); variants.replaceChildren(); return; }
    const different = group.languages.filter((_, column) => new Set(group.variants.map(v => v.texts[column])).size > 1).map(name => name.replace(/ \([^()]*\)$/, ''));
    heading.textContent = `${group.file} · Key: ${group.key}` + (different.length ? ' · Khác: ' + different.join(', ') : ' · Giống nội dung ngôn ngữ');
    keep.replaceChildren(...(conflict(group) ? [option('', '— Chọn bản giữ lại sau khi so sánh nội dung —')] : []), ...group.variants.map((v, i) => option(i, label(v, i))));
    const choice = conflict(group) ? choices.get(current) : 0;
    keep.value = choice ?? '';
    const texts = documents(group);
    variants.replaceChildren(...group.variants.map((v, i) => {
      const act = () => { if (task.busy || window.getSelection().toString()) return; choice === i ? nextConflict() : choose(i); };
      return el('div', {class: 'variant' + (choice === i ? ' kept' : ''), tabIndex: 0, onclick: act, onkeydown: event => { if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); act(); } }},
        el('b', {}, (choice === i ? 'ĐANG GIỮ BẢN NÀY · ' : 'Bấm để giữ · ') + label(v, i)), el('div', {class: 'viewer scroll'}, texts[i]));
    }));
  };
  const choose = i => {
    if (!conflict(groups[current])) return;
    i === null ? choices.delete(current) : choices.set(current, i);
    update(); show();
    if (i !== null) nextConflict();
  };
  keep.onchange = () => choose(keep.value === '' ? null : Number(keep.value));
  const nextConflict = () => {
    for (let n = 1; n <= groups.length; n++) {
      const i = (current + n) % groups.length;
      if (conflict(groups[i]) && !choices.has(i)) return select(i);
    }
  };
  list.onkeydown = event => { const step = {ArrowDown: 1, ArrowUp: -1}[event.key]; if (step && groups.length) { event.preventDefault(); select(Math.min(groups.length - 1, Math.max(0, current + step))); } };
  const clearAll = () => { groups = []; choices.clear(); current = -1; ready = false; show(); update(); };
  const failed = (_, text, error) => {
    if (!error) return;
    clearAll();
    summary.textContent = 'Không thể hoàn tất. Kiểm tra lại trước khi tiếp tục.';
    status.textContent = 'LỖI: ' + text;
    app.log('FAIL', text);
  };
  const scan = async () => {
    clearAll();
    summary.textContent = 'Đang kiểm tra toàn bộ term trong các file đã chọn…'; status.textContent = '';
    if (!await run(async () => { groups = await api.CheckDuplicates() ?? []; }, failed)) return;
    const conflicts = groups.filter(conflict).length, extra = groups.reduce((sum, g) => sum + g.variants.reduce((s, v) => s + v.count, 0) - 1, 0);
    summary.textContent = `${state.files.length} file · ${groups.length} key trùng · ${groups.length - conflicts} key giống nội dung ngôn ngữ · ${conflicts} key cần chọn · ${extra} bản ghi dư sẽ xóa`;
    app.log(groups.length ? 'WARNING' : 'SUCCESS', summary.textContent);
    ready = true;
    if (groups.length) select(0); else update();
  };
  const clean = async () => {
    const extra = groups.reduce((sum, g) => sum + g.variants.reduce((s, v) => s + v.count, 0) - 1, 0), files = new Set(groups.map(g => g.file)).size;
    let result;
    ready = false;
    status.textContent = 'Đang sao lưu và xóa các bản ghi dư…';
    if (!await run(async () => { result = await api.CleanDuplicates(Object.fromEntries(choices)); }, failed)) return;
    clearAll();
    summary.textContent = `Đã xóa ${extra} bản ghi dư trong ${files} file; mỗi key còn một bản.`;
    status.textContent = `Bản sao lưu: ${result.path}\nQuay lại Unity và Refresh (Ctrl+R).`;
    backup.disabled = false;
    app.log('SUCCESS', summary.textContent);
  };
  const quiet = onBusy(() => update());
  let close;
  const closeButton = button('Đóng', () => close());
  const names = state.files.join(', ');
  dialog('Unity Locale — Kiểm tra và xóa duplicate key', [1120, 780], shut => { close = shut; return [
    bar(el('span', {class: 'grow muted'}, 'Nội dung giống nhau: giữ bản đầu. Nội dung khác nhau: chọn bản cần giữ trước khi xóa.'), rulesButton), rules,
    bar(el('span', {class: 'grow', title: state.files.join('\n')}, `${state.files.length} file · ${names.length <= 140 ? names : names.slice(0, 137) + '…'}`), again),
    el('p', {class: 'muted'}, 'Thư mục asset: ' + state.settings.unity_folder), summary,
    splitter(list, el('div', {class: 'stack'}, heading, bar(el('span', {class: 'grow'}, 'Đối chiếu với Bản 1 · − đỏ: dòng gốc có thay đổi · + xanh: dòng tương ứng ở bản khác. Bấm bản muốn giữ.'), full), bar('Giữ lại:', keep, next), variants), 150),
    status, meter, el('p', {class: 'muted'}, 'Lưu asset và thoát Play Mode trong Unity trước khi xóa bản trùng.'), bar(backup, grow(), apply, closeButton)]; },
  {closing: () => !task.busy, closed: () => { quiet(); app.refresh(); }});
  scan();
}

// ---- Desc cleanup ----------------------------------------------------------------------------

export function openDesc(app) {
  const mode = el('select', {'aria-label': 'Phạm vi gỡ Desc'}, option('marks', 'Chỉ gỡ dấu mapping, ngôn ngữ và độ dài'), option('all', 'Xóa toàn bộ Desc, kể cả ghi chú'));
  const status = el('p', {role: 'status', class: 'pre'}), total = app.state().files.length;
  let edits = [], ready = false;
  const selection = new Selection(() => list.redraw());
  const list = virtual('desc', ['File Unity', 'Key', 'Desc hiện tại', 'Desc sau khi gỡ'], [150, 200, 260, 230], async offset => ({total: edits.length, items: edits.slice(offset, offset + 200)}),
    e => [baseName(e.file), e.key, e.before, e.after].map(text => el('td', {class: 'one', title: text}, text.split('\n')[0] + (text.includes('\n') ? '…' : ''))), selection);
  const show = (_, text, error) => { status.textContent = text; if (error) app.log('FAIL', text); };
  const preview = async () => {
    edits = []; ready = false; list.refresh();
    status.textContent = 'Đang xem trước…';
    let view;
    if (!await run(async () => { view = await api.PreviewDesc(mode.value === 'marks'); }, show)) return;
    edits = view.edits ?? []; ready = edits.length > 0;
    await list.refresh();
    status.textContent = ready ? `${edits.length} bản ghi sẽ đổi trong ${view.files}/${total} file Unity.` : `Đã kiểm tra ${total} file Unity. Không có Desc cần gỡ.`;
    controls();
  };
  const write = async () => {
    ready = false;
    status.textContent = 'Đang sao lưu và gỡ Desc…';
    let result;
    if (!await run(async () => { result = await api.ApplyDesc(); }, show)) return;
    backup.hidden = false;
    status.textContent = `Đã gỡ Desc của ${edits.length} bản ghi. Bản sao lưu ở ${result.path}`;
    app.log('SUCCESS', status.textContent);
  };
  const backup = button('Mở bản sao lưu', () => api.OpenBackup()), again = button('Xem trước', preview), apply = button('Gỡ Desc trong asset', write, 'primary');
  backup.hidden = true;
  mode.onchange = preview;
  const controls = () => { mode.disabled = again.disabled = task.busy; apply.disabled = task.busy || !ready; };
  const quiet = onBusy(controls);
  dialog('Gỡ Desc trong Unity', [880, 480], () => [mode, list, status, bar(backup, grow(), again, apply)], {closing: () => !task.busy, closed: () => { quiet(); app.refresh(); }});
  preview();
}

// ---- settings ----------------------------------------------------------------------------------

const heading = (name, title, subtitle) => el('div', {class: 'heading'}, el('span', {class: 'tile big'}, icon(name)), el('div', {}, el('h1', {}, title), el('p', {class: 'muted'}, subtitle)));
const card = (name, title, subtitle, ...rest) => el('section', {class: 'card'}, bar(el('span', {class: 'tile'}, icon(name)), el('div', {}, el('h2', {}, title), subtitle)), ...rest);
const muted = text => el('p', {class: 'muted'}, text);

export function openSettings(app, target) {
  const option_ = el('select', {class: 'grow', 'aria-label': 'Cách ghi dữ liệu', onchange: () => app.save(() => api.SetOption(option_.value))}, option('RAW', 'Giữ nguyên dữ liệu (RAW)'), option('USER_ENTERED', 'Google tự nhận diện'));
  option_.value = app.state().settings.value_input_option;
  const client = el('input', {type: 'text', readOnly: true, class: 'grow', 'aria-label': 'OAuth Client'}), account = el('p'), log = el('textarea', {readOnly: true, rows: 5, placeholder: 'Nhật ký đăng nhập Google…'});
  const note = text => { log.value += (log.value ? '\n' : '') + text; log.scrollTop = log.scrollHeight; };
  let doing = '', release = null, downloaded = false;
  const choose = iconButton('folder', 'Chọn file', async () => {
    const before = app.state().clientText;
    try { await app.refresh(await api.ChooseClient()); } catch (error) { ask('OAuth Client không hợp lệ', reason(error)); return; }
    if (app.state().clientText !== before) note('Đã cài OAuth Client: ' + app.state().clientText);
    show(); app.title();
  });
  const login = iconButton('login', '', async () => {
    if (doing) { login.lastChild.textContent = 'Đang dừng…'; login.disabled = true; api.Stop(); return; }
    log.value = ''; doing = 'login';
    account.textContent = 'Đang chờ đăng nhập trên trình duyệt…';
    if (app.state().signedIn) await api.SignOut();
    let message = 'Đăng nhập Google thành công.';
    await run(() => api.SignIn(), (_, text, error) => { if (error) message = text; });
    doing = '';
    note(message);
    await app.refresh();
    show(); app.title();
    if (!app.state().signedIn && !message.includes('dừng')) ask('Đăng nhập Google', message);
  });
  const logout = iconButton('logout', 'Đăng xuất', async () => {
    let message = 'Đã đăng xuất Google trên máy này.';
    try { await api.SignOut(); } catch (error) { message = reason(error); }
    await app.refresh(); show(); app.title();
    ask('Đăng xuất Google', message);
  });
  const repository = el('input', {type: 'text', class: 'grow', value: app.state().repository, placeholder: 'owner/Import_Localize'});
  const auto = check('Tự động kiểm tra khi mở ứng dụng', event => api.SetAutoUpdate(event.target.checked));
  auto.firstChild.checked = app.state().settings.auto_check_updates;
  const latest = el('b', {}, 'Chưa kiểm tra'), message = muted('Nhấn Kiểm tra cập nhật để tìm bản mới.'), meter = el('progress', {max: 100, value: 0});
  const notes = el('textarea', {readOnly: true, class: 'grow', placeholder: 'Ghi chú phát hành sẽ hiển thị tại đây.'});
  const page = iconButton('external-link', 'Mở trang Release', () => api.OpenRelease());
  const saveRepository = async () => {
    try { repository.value = await api.SetRepository(repository.value); return true; }
    catch (error) { await ask('Nguồn cập nhật không hợp lệ', reason(error)); repository.focus(); return false; }
  };
  const find = iconButton('info', 'Kiểm tra cập nhật', async () => {
    if (!await saveRepository()) return;
    release = null; downloaded = false; doing = 'check'; show();
    latest.textContent = 'Đang kiểm tra…'; message.textContent = 'Đang kết nối GitHub Releases…'; meter.removeAttribute('value');
    try {
      release = await api.CheckUpdate();
      latest.textContent = 'v' + release.version;
      notes.value = release.notes || 'Bản phát hành không có ghi chú.';
      message.textContent = release.newer ? `Có bản cập nhật v${release.version}. File cài đặt đã được xác minh bằng SHA-256 trước khi thay thế ứng dụng.` : `Bạn đang dùng phiên bản mới nhất (v${app.state().version}).`;
    } catch (error) { latest.textContent = 'Không xác định'; message.textContent = reason(error); ask('Kiểm tra cập nhật', reason(error)); }
    meter.value = 0; doing = ''; show();
  });
  const install = iconButton('upload', '', async () => {
    if (doing === 'download') { install.disabled = true; install.lastChild.textContent = 'Đang dừng…'; api.Stop(); return; }
    if (!downloaded) {
      doing = 'download'; message.textContent = `Đang tải bản v${release.version}…`;
      downloaded = await run(() => api.DownloadUpdate(), (percent, text, error) => { meter.value = percent; message.textContent = text; if (error && !text.includes('dừng')) ask('Cập nhật ứng dụng', text); });
      doing = ''; show();
      if (!downloaded) return;
      meter.value = 100; message.textContent = `Bản v${release.version} đã sẵn sàng để cài đặt.`;
    }
    if (await ask('Cài đặt bản cập nhật', `Ứng dụng sẽ đóng, cài bản v${release.version} rồi tự mở lại.\n\nCấu hình và token Google trong AppData được giữ nguyên. Tiếp tục?`, ['Có', 'Không']) !== 0) return;
    await run(() => api.InstallUpdate(), (_, text, error) => { if (error) ask('Không thể chạy cập nhật', text); });
  });
  const show = () => {
    const s = app.state();
    client.value = client.title = s.clientText;
    if (doing !== 'login') account.textContent = s.signedIn ? 'Đã có phiên đăng nhập Google trên máy này. Nhấn Đổi tài khoản để đăng nhập lại.' : 'Chưa đăng nhập Google.';
    login.lastChild.textContent = doing === 'login' ? 'Dừng đăng nhập' : s.signedIn ? 'Đổi tài khoản' : 'Đăng nhập Google';
    login.disabled = !s.clientReady || Boolean(doing) && doing !== 'login';
    logout.disabled = !s.signedIn || Boolean(doing);
    option_.disabled = choose.disabled = closeButton.disabled = Boolean(doing);
    find.disabled = Boolean(doing); page.disabled = !release?.page;
    install.disabled = !release?.newer || Boolean(doing) && doing !== 'download';
    install.lastChild.textContent = doing === 'download' ? 'Dừng tải' : downloaded ? 'Cài đặt và khởi động lại' : 'Tải và cài đặt';
    for (const tab of tabs) tab.disabled = Boolean(doing) && !tab.classList.contains('active');
  };
  const google = el('div', {class: 'stack scroll grow'},
    target && card('sheet', 'GOOGLE SHEET ĐÍCH', muted('Cách ghi dữ liệu từ Unity lên các tab upload_*'), bar('Dữ liệu', option_)),
    card('oauth', 'OAUTH CLIENT', muted('Chọn JSON của OAuth Client loại Desktop app'), bar(client, choose, iconButton('folder', 'Mở thư mục', () => api.OpenConfigFolder()))),
    card('google', 'TÀI KHOẢN GOOGLE', account, bar(grow(), logout, login)), log,
    el('p', {class: 'hint'}, icon('info'), ' Token chỉ được lưu trên máy hiện tại và không được đưa vào Git hoặc bản build.'));
  const updates = el('div', {class: 'stack scroll grow', hidden: true},
    card('download', 'NGUỒN CẬP NHẬT', muted('Lấy bản phát hành mới nhất từ GitHub Releases'), bar('Repository', repository), auto),
    el('section', {class: 'card stack grow'}, el('div', {class: 'pairs'}, 'Phiên bản hiện tại', el('b', {}, 'v' + app.state().version), 'Phiên bản mới nhất', latest), message, meter, notes, bar(page, grow(), find, install)));
  const tabs = [['Google Sheets', google], ['Cập nhật', updates]].map(([name, view]) => button(name, () => { google.hidden = view !== google; updates.hidden = view !== updates; tabs.forEach(tab => tab.classList.toggle('active', tab === tabs[view === google ? 0 : 1])); }, 'tab'));
  tabs[0].classList.add('active');
  let close;
  const closeButton = button('Đóng', () => close(), 'wide');
  const quiet = onBusy(show);
  dialog('Cài đặt — Import Localize', [780, target ? 776 : 740], shut => { close = shut; return [heading('settings', 'Cài đặt Import Localize', 'Thiết lập Sheet đích, tài khoản Google và cập nhật ứng dụng'), el('nav', {class: 'tabs'}, tabs), google, updates, bar(grow(), closeButton)]; },
    {closing: () => { if (doing) { ask('Tác vụ đang chạy', 'Hãy dừng hoặc hoàn tất tác vụ trong Cài đặt trước khi đóng cửa sổ.'); return false; } return true; },
      closed: () => { quiet(); api.SetRepository(repository.value).catch(() => {}); app.refresh(); app.title(); }});
  show();
}

// ---- help -----------------------------------------------------------------------------------------

const help = `# Chọn bảng tính và thư mục
Dán link Google Sheets hoặc Drive ở đầu màn hình rồi kiểm tra tên bảng tính. Ở *Thư mục Unity locale*, chọn thư mục chứa các file locale_<mã>.asset. Bấm số tệp để xem tên các file, hoặc *Quét lại* sau khi đổi tên hay di chuyển file. App nhớ thư mục cho lần mở sau.
# Truyền dữ liệu Sheet ↔ Unity
*Unity → Sheet* ghi từng asset lên tab upload_<mã> cùng mã. Tab chưa có sẽ được tạo, tab có nội dung khác sẽ được thay nội dung.
*Sheet → Unity* nhận từng tab export_<mã> vào asset cùng mã. Lưu asset và thoát Play Mode trước khi ghi. App sao lưu asset trước khi ghi. Mở lại Unity hoặc Refresh để nạp bản dịch.
Bấm *Xem trước* để đối chiếu trước khi ghi. Đọc từng hàng từ *Nguồn* sang *Đích*. Các ô màu cho biết số key thêm (xanh lá), xóa (đỏ), sửa (vàng) và giữ (xám).
# Duyệt bản sửa từ file
Mở *Kiểm tra dữ liệu → Duyệt bản sửa từ file…*. Bấm *Sao chép hướng dẫn cho Claude* rồi dán vào đoạn chat review để nó xuất bản sửa ra file. App tự đối chiếu khi file thay đổi và cho biết key nào được thêm, sửa hoặc xóa.
Chọn *Unity* hoặc *Google Sheet*, bỏ dấu các mục không đồng ý rồi ghi. Sau khi ghi lên Sheet, chạy DG Dịch → Đồng bộ trên Sheet.
# Ví dụ ghép mã pt-BR
*locale_pt-BR.asset* ghi lên tab *upload_pt-BR* và nhận từ tab *export_pt-BR*. Tên file, cột dịch Portuguese (Brazil) và mLanguages.Code trong asset cùng chỉ mã pt-BR. Mỗi mã chỉ có một file và một tab cho mỗi chiều.
# Kiểm tra dữ liệu
Mở menu *Kiểm tra dữ liệu*. *Kiểm tra mapping* đọc toàn bộ locale_\u2217.asset trong thư mục Unity đã chọn và đối chiếu với mapping.json. *Kiểm tra key trùng trong asset…* tìm và xóa bản ghi trùng. *Gỡ Desc trong Unity…* dọn mô tả hoặc dấu cũ trong asset.
Kiểm tra độ dài bản dịch đối chiếu các asset Unity với tiếng Anh theo key. Xanh là vừa hoặc ngắn hơn, vàng là dài hơn trong ngưỡng cho phép, đỏ là vượt ngưỡng. Ngưỡng đỏ mặc định là trên 130% độ dài tiếng Anh.
Chọn dòng trong kết quả kiểm tra rồi bấm Đánh dấu Desc để thêm Wrong mapping hoặc Text length vào Desc của key và ngôn ngữ đó khi ghi lên Sheet. Mở Dấu Desc chờ xuất để xem hoặc gỡ dấu của bảng tính hiện tại.
Mở *Cài đặt* để đăng nhập Google, chỉnh cách ghi dữ liệu hoặc cập nhật app. Ctrl+O trỏ vào thư mục Unity. Ctrl+L trỏ vào ô link. F1 mở hướng dẫn.`;

export function openHelp() {
  dialog('Hướng dẫn — Import Localize', [860, 720], close => [heading('help', 'Hướng dẫn Import Localize', 'Chuyển bản địa hóa giữa Unity và Google Sheets'),
    el('div', {class: 'viewer scroll grow help'}, help.split('\n').map(line => line.startsWith('# ') ? el('h3', {}, line.slice(2))
      : el('p', {}, line.split('*').map((part, i) => i % 2 ? el('b', {}, part) : part.replaceAll('\u2217', '*'))))),
    el('p', {class: 'hint'}, icon('info'), ' Kiểm tra tên nguồn, đích và số thay đổi trong bản xem trước trước khi ghi.'), bar(grow(), button('Đã hiểu', close, 'wide'))]);
}
