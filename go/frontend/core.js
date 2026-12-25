// Building blocks shared by the main page and the dialogs.
import icons from './icons.js';

export const api = window.go.main.App;
export const $ = id => document.getElementById(id);

// el builds DOM nodes. Localization text only ever enters as text, never as HTML.
export function el(tag, props, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(props ?? {})) {
    if (value === undefined || value === null) continue;
    if (name === 'class') node.className = value;
    else if (name in node && name !== 'style') node[name] = value;
    else node.setAttribute(name, value);
  }
  node.append(...children.flat(9).filter(c => c !== null && c !== undefined && c !== false));
  return node;
}

// reason is the message of a failed call, without the error type.
export const reason = error => error?.message ?? String(error);

export const icon = name => el('span', {class: 'glyph', innerHTML: icons[name]});
export const button = (text, onclick, className) => el('button', {type: 'button', class: className, onclick}, text);
export const iconButton = (name, text, onclick, className) => { const b = button(text, onclick, className); b.prepend(icon(name), ' '); return b; };
export const option = (value, text) => el('option', {value}, text);
export const bar = (...children) => el('div', {class: 'bar'}, ...children);
export const grow = () => el('span', {class: 'grow'});
export const baseName = path => path.split(/[\\/]/).pop();

export function later(action, wait = 150) {
  let timer;
  return () => { clearTimeout(timer); timer = setTimeout(action, wait); };
}

// ---- one long task at a time --------------------------------------------------

const listeners = new Set();
export const task = {busy: false, onProgress: null};
export const onBusy = listener => { listeners.add(listener); return () => listeners.delete(listener); };

// run executes one long operation; show receives progress and errors.
export async function run(work, show) {
  if (task.busy) return false;
  const set = on => { task.busy = on; for (const listener of [...listeners]) listener(on); };
  task.onProgress = show;
  set(true);
  try {
    await work();
    return true;
  } catch (error) {
    show(0, reason(error), true);
    return false;
  } finally {
    task.onProgress = null;
    set(false);
  }
}

// ---- tables ---------------------------------------------------------------------

// grid makes a table whose columns can be dragged. A chosen layout is remembered
// per table name; a double click on a border restores the initial widths.
// The last column takes the free space, so a dragged border follows the pointer.
// With paired set, a border moves width between its two columns instead.
export function grid(name, titles, body, initial, paired) {
  const heads = titles.map(title => el('th', {title}, title));
  const table = el('table', {class: 'grid'}, el('thead', {}, el('tr', {}, heads)), body);
  const key = `columns:${name}:${heads.length}`;
  let layout;
  const use = widths => {
    const total = widths?.reduce((a, b) => a + b, 0);
    heads.forEach((head, i) => { head.style.width = !widths ? '' : paired ? 100 * widths[i] / total + '%' : i < widths.length - 1 ? widths[i] + 'px' : ''; });
    table.style.width = widths && !paired ? `max(100%, ${total}px)` : '';
    layout = widths;
    table.classList.toggle('sized', Boolean(widths));
  };
  table.reset = () => { localStorage.removeItem(key); use(initial); };
  heads.forEach((head, i) => {
    const grip = el('span', {class: 'grip', title: 'Kéo để chỉnh cột. Nhấp đúp để về độ rộng ban đầu.'});
    grip.onpointerdown = event => {
      const widths = heads.map(h => Math.round(h.getBoundingClientRect().width)), from = widths[i], after = widths[i + 1], last = widths.length - 1;
      if (!paired && i < last && layout) widths[last] = layout[last];
      drag(event, grip, move => {
        const x = Math.max(40 - from, paired ? Math.min(after - 40, move.x) : move.x);
        widths[i] = from + x;
        if (paired) widths[i + 1] = after - x;
        use(widths);
      }, () => {
        if (widths[i] !== from) localStorage.setItem(key, JSON.stringify(widths));
      });
    };
    grip.ondblclick = table.reset;
    if (!paired || i < heads.length - 1) head.append(grip);
  });
  let saved;
  try { saved = JSON.parse(localStorage.getItem(key)); } catch { /* use the initial widths */ }
  use(saved?.length === heads.length ? saved : initial);
  return table;
}

// ---- comments --------------------------------------------------------------------

// comment marks a cell with a corner, like a spreadsheet comment. Pointing at the cell
// opens the text beside it, so a long explanation never stretches the row.
const comments = new WeakMap();
export function comment(cell, build) {
  comments.set(cell, build);
  cell.classList.add('noted');
  cell.title = ''; // also hides the title of the row
  return cell;
}

let popup, owner, waiting, next;
const hideComment = () => { clearTimeout(waiting); popup?.remove(); popup = owner = next = undefined; };
const showComment = (cell, y) => {
  hideComment();
  if (!cell.isConnected) return;
  owner = cell;
  popup = el('div', {class: 'comment scroll', role: 'tooltip', popover: 'manual'}, comments.get(cell)());
  (cell.closest('dialog') ?? document.body).append(popup); // outside a modal dialog it could not be scrolled
  popup.showPopover();
  const at = cell.getBoundingClientRect(), size = popup.getBoundingClientRect(), fits = at.right + size.width <= innerWidth - 4;
  popup.style.left = Math.max(4, fits ? at.right - 1 : at.left - size.width + 1) + 'px';
  popup.style.top = Math.max(4, Math.min(Math.max(at.top, y - 40), innerHeight - size.height - 4)) + 'px';
};
document.addEventListener('pointerover', event => {
  if (popup?.contains(event.target)) { clearTimeout(waiting); next = owner; return; }
  const cell = event.buttons ? undefined : event.target.closest?.('.noted');
  if (cell === next) return;
  next = cell;
  clearTimeout(waiting);
  waiting = setTimeout(() => cell ? cell !== owner && showComment(cell, event.clientY) : hideComment(), cell ? 120 : 200);
});
document.addEventListener('pointerdown', event => { if (!popup?.contains(event.target)) hideComment(); });
document.addEventListener('scroll', event => { if (popup && !popup.contains(event.target)) hideComment(); }, true);
document.addEventListener('keydown', () => hideComment(), true);
document.documentElement.addEventListener('pointerleave', hideComment);

export function drag(event, handle, move, done) {
  if (event.button !== 0) return;
  event.preventDefault();
  handle.setPointerCapture(event.pointerId);
  handle.onpointermove = e => move({x: Math.round(e.clientX - event.clientX), y: Math.round(e.clientY - event.clientY)});
  handle.onpointerup = handle.onpointercancel = () => { handle.onpointermove = handle.onpointerup = handle.onpointercancel = null; done?.(); };
}

// splitter puts a draggable bar after first; size is its initial height or width.
export function splitter(first, second, size, vertical = true) {
  const side = vertical ? 'height' : 'width', handle = el('div', {class: vertical ? 'handle' : 'handle across'});
  first.style.flex = `0 0 ${size}px`;
  second.style.flex = '1 1 0';
  handle.onpointerdown = event => {
    const from = first.getBoundingClientRect()[side], room = handle.parentNode.getBoundingClientRect()[side];
    drag(event, handle, move => { first.style.flexBasis = Math.min(room - 90, Math.max(70, from + (vertical ? move.y : move.x))) + 'px'; });
  };
  return el('div', {class: vertical ? 'splitter' : 'splitter across'}, first, handle, second);
}

// Selection keeps chosen row numbers with the usual Ctrl, Shift and arrow keys.
export class Selection {
  constructor(changed) { this.rows = new Set(); this.total = 0; this.anchor = this.current = -1; this.changed = changed; }
  reset(total) { this.rows.clear(); this.total = total; this.anchor = this.current = -1; }
  only(row) { this.rows = new Set([row]); this.anchor = this.current = row; this.changed(); }
  toggle(row) { this.rows.has(row) ? this.rows.delete(row) : this.rows.add(row); this.anchor = this.current = row; this.changed(); }
  all() { this.rows = new Set(Array(this.total).keys()); this.changed(); }
  extend(row) {
    const from = Math.max(0, this.anchor);
    this.rows.clear();
    for (let i = Math.min(from, row); i <= Math.max(from, row); i++) this.rows.add(i);
    this.anchor = from; this.current = row;
    this.changed();
  }
  click(event, row) { event.shiftKey ? this.extend(row) : event.ctrlKey ? this.toggle(row) : this.only(row); }
  // key handles a key press and returns the row to scroll to.
  key(event) {
    if (event.ctrlKey && event.key.toLowerCase() === 'a') { event.preventDefault(); this.all(); return -1; }
    const step = {ArrowDown: 1, ArrowUp: -1, PageDown: 10, PageUp: -10, Home: -Infinity, End: Infinity}[event.key];
    if (!step || !this.total) return -1;
    event.preventDefault();
    const row = Math.min(this.total - 1, Math.max(0, this.current + step));
    event.shiftKey ? this.extend(row) : this.only(row);
    return row;
  }
  ranges() {
    const out = [];
    for (const row of [...this.rows].sort((a, b) => a - b)) {
      if (out.length && out.at(-1)[1] === row - 1) out.at(-1)[1] = row; else out.push([row, row]);
    }
    return out;
  }
}

const blockSize = 200;

// virtual shows a long list of equally high rows, loading only what is visible.
// load(offset) returns {total, items}; row(item, index) returns the cells.
export function virtual(name, titles, widths, load, row, selection) {
  const height = 30, top = el('tbody'), body = el('tbody'), bottom = el('tbody');
  const table = titles ? grid(name, titles, [top, body, bottom], widths) : el('table', {class: 'grid'}, top, body, bottom);
  const list = el('div', {class: 'list scroll', tabIndex: 0}, table);
  const pad = (part, size) => part.replaceChildren(...(size ? [el('tr', {style: `height:${size}px`})] : []));
  let blocks = new Map(), total = 0, turn = 0, drawn = '';
  const fetchBlock = async index => {
    const mine = turn;
    blocks.set(index, null);
    const page = await load(index * blockSize);
    if (mine !== turn) return;
    blocks.set(index, page.items);
    drawn = '';
    draw();
  };
  const draw = () => {
    const first = Math.max(0, Math.floor(list.scrollTop / height) - 8), last = Math.min(total, first + Math.ceil(list.clientHeight / height) + 18);
    for (let b = Math.floor(first / blockSize); b * blockSize < last; b++) if (!blocks.has(b)) fetchBlock(b);
    if (drawn === `${first}-${last}`) return;
    drawn = `${first}-${last}`;
    const rows = [];
    for (let i = first; i < last; i++) {
      const item = blocks.get(Math.floor(i / blockSize))?.[i % blockSize];
      rows.push(el('tr', {class: selection.rows.has(i) ? 'chosen' : '', onmousedown: e => { if (e.shiftKey) e.preventDefault(); }, onclick: e => selection.click(e, i)},
        item ? row(item, i) : el('td', {colSpan: titles?.length ?? 1}, '…')));
    }
    pad(top, first * height); body.replaceChildren(...rows); pad(bottom, (total - last) * height);
  };
  list.onscroll = draw;
  new ResizeObserver(draw).observe(list);
  list.onkeydown = event => {
    const at = selection.key(event);
    if (at < 0) return;
    if (at * height < list.scrollTop) list.scrollTop = at * height;
    else if ((at + 2) * height > list.scrollTop + list.clientHeight) list.scrollTop = (at + 2) * height - list.clientHeight;
  };
  // refresh reloads everything; keep leaves the scroll position and selection alone.
  list.refresh = async keep => {
    const mine = ++turn;
    const at = keep ? Math.floor(list.scrollTop / height / blockSize) : 0;
    const page = await load(at * blockSize);
    if (mine !== turn) return null;
    blocks = new Map([[at, page.items]]);
    total = page.total;
    if (!keep) { selection.reset(total); list.scrollTop = 0; }
    drawn = '';
    draw();
    return page;
  };
  list.redraw = () => { drawn = ''; draw(); };
  list.item = index => blocks.get(Math.floor(index / blockSize))?.[index % blockSize];
  return list;
}

// ---- dialogs ----------------------------------------------------------------------

// dialog opens a movable, resizable window over the page. closing may refuse.
export function dialog(title, [width, height], build, {closing, closed} = {}) {
  const node = el('dialog', {'aria-label': title, style: `width:${width}px;height:${height}px`});
  const close = () => { if (!closing || closing()) node.close(); };
  const zoom = el('button', {type: 'button', class: 'ghost', tabIndex: -1, title: 'Phóng to', onclick: () => node.classList.toggle('full')}, '▢');
  const caption = el('div', {class: 'caption'}, el('span', {class: 'grow'}, title), zoom, el('button', {type: 'button', class: 'ghost', tabIndex: -1, title: 'Đóng', 'aria-label': 'Đóng', onclick: close}, '✕'));
  let at = {x: 0, y: 0};
  caption.onpointerdown = event => {
    if (event.target.closest('button') || node.classList.contains('full')) return;
    const from = at;
    drag(event, caption, move => { at = {x: from.x + move.x, y: from.y + move.y}; node.style.translate = `${at.x}px ${at.y}px`; });
  };
  caption.ondblclick = event => { if (!event.target.closest('button')) zoom.click(); };
  node.append(caption, el('div', {class: 'content'}, ...build(close, node)));
  node.addEventListener('cancel', event => { event.preventDefault(); if (event.target === node) close(); });
  node.addEventListener('close', () => { node.remove(); closed?.(); });
  document.body.append(node);
  node.showModal();
  return node;
}

// ask shows a message box and resolves to the index of the pressed button.
export function ask(title, text, buttons = ['OK'], preset = 0) {
  return new Promise(resolve => {
    let answer = buttons.length - 1;
    const node = dialog(title, [440, 0], close => [el('p', {class: 'pre'}, text),
      bar(grow(), ...buttons.map((label, i) => button(label, () => { answer = i; close(); }, i === preset ? 'primary' : '')))], {closed: () => resolve(answer)});
    node.style.height = 'fit-content';
    node.querySelectorAll('.content button')[preset].focus();
  });
}

// findKey lets Ctrl+F focus the search box of a dialog.
export function findKey(node, search) {
  node.addEventListener('keydown', event => { if (event.ctrlKey && event.key.toLowerCase() === 'f') { event.preventDefault(); search.focus(); search.select(); } });
}

// ---- text comparison -----------------------------------------------------------------

// opcodes describes how to turn list a into b, as [equal, i, j, k, l].
function opcodes(a, b) {
  let start = 0, endA = a.length, endB = b.length;
  while (start < endA && start < endB && a[start] === b[start]) start++;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) { endA--; endB--; }
  const rows = endA - start, cols = endB - start, out = [];
  const add = (equal, i, j, k, l) => {
    const last = out.at(-1);
    if (i === j && k === l) return;
    if (last && last[0] === equal) { last[2] = j; last[4] = l; } else out.push([equal, i, j, k, l]);
  };
  add(true, 0, start, 0, start);
  if (rows * cols > 250000) add(false, start, endA, start, endB);
  else {
    const best = Array.from({length: rows + 1}, () => new Uint16Array(cols + 1));
    for (let i = rows - 1; i >= 0; i--) for (let j = cols - 1; j >= 0; j--)
      best[i][j] = a[start + i] === b[start + j] ? best[i + 1][j + 1] + 1 : Math.max(best[i + 1][j], best[i][j + 1]);
    let i = 0, j = 0;
    while (i < rows || j < cols) {
      const x = start + i, y = start + j;
      if (i < rows && j < cols && a[x] === b[y]) { add(true, x, x + 1, y, y + 1); i++; j++; }
      else if (j >= cols || i < rows && best[i + 1][j] >= best[i][j + 1]) { add(false, x, x + 1, y, y); i++; }
      else { add(false, x, x, y, y + 1); j++; }
    }
  }
  add(true, endA, a.length, endB, b.length);
  return out;
}

const words = text => text.match(/<[^<>\n]+>|[\p{L}\p{M}\p{N}_]+|\s+|[^\p{L}\p{M}\p{N}_\s]/gu) ?? [];

function markWords(before, after) {
  const a = words(before), b = words(after), left = [], right = [];
  for (const [equal, i, j, k, l] of opcodes(a, b)) {
    const old = a.slice(i, j).join(''), fresh = b.slice(k, l).join('');
    if (old) left.push(equal ? old : el('del', {}, old));
    if (fresh) right.push(equal ? fresh : el('ins', {}, fresh));
  }
  return [left, right];
}

// fieldDiff shows numbered changed lines with two lines of context.
export function fieldDiff(before, after, full, beforeOnly) {
  if (before === undefined && after === undefined) return el('p', {}, el('i', {}, 'Cả hai bản đều thiếu ô này.'));
  const old = before?.split('\n') ?? [], fresh = after?.split('\n') ?? [], rows = [];
  const row = (a, b, sign, content) => {
    const parts = [content].flat().map(part => typeof part === 'string' ? part.replaceAll('\r', '␍') : part);
    return el('tr', {class: sign === '−' ? 'old' : sign === '+' ? 'new' : ''}, el('td', {class: 'line'}, a ?? ''), el('td', {class: 'line'}, b ?? ''), el('td', {}, el('b', {}, sign)), el('td', {class: 'text'}, parts));
  };
  const fold = count => { if (count > 0) rows.push(el('tr', {}, el('td', {colSpan: 4}, el('i', {}, `⋯ ${count} dòng không đổi`)))); };
  const codes = opcodes(old, fresh);
  codes.forEach(([equal, i, j, k, l], at) => {
    if (equal) {
      const everything = full || codes.length === 1;
      const head = everything ? j : at === 0 ? i : Math.min(j, i + 2), tail = everything ? j : at === codes.length - 1 ? j : Math.max(head, j - 2);
      for (let n = i; n < head; n++) rows.push(row(n + 1, k + n - i + 1, '', old[n]));
      fold(tail - head);
      for (let n = tail; n < j; n++) rows.push(row(n + 1, k + n - i + 1, '', old[n]));
      return;
    }
    for (let n = 0; n < Math.max(j - i, l - k); n++) {
      const a = i + n, b = k + n, both = a < j && b < l;
      const [left, right] = both ? markWords(old[a], fresh[b]) : [old[a], fresh[b]];
      if (a < j) rows.push(row(a + 1, null, '−', left));
      if (b < l && !beforeOnly) rows.push(row(null, b + 1, '+', right));
    }
  });
  return el('table', {class: 'diff'}, el('thead', {}, el('tr', {}, el('th', {class: 'line'}, 'Trước'), el('th', {class: 'line'}, 'Sau'), el('th', {class: 'sign'}), el('th', {}, 'Nội dung'))), el('tbody', {}, rows));
}
