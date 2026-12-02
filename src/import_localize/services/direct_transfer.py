"""Snapshot a direct Unity/Sheet transfer, then apply exactly the reviewed rows."""
from __future__ import annotations

from collections import deque
from concurrent.futures import ThreadPoolExecutor, wait
from dataclasses import dataclass, field
from pathlib import Path
from threading import Event
from typing import Literal

from import_localize.models.import_job import CsvBundle, ImportJob
from import_localize.services import google_service as sheets
from import_localize.services.desc_annotations import clean_upload_mapping
from import_localize.services.csv_service import bundle_from_asset_rows, validate_worksheet_title
from import_localize.services.transfer_files import (
    TransferFileError, parse_tab_code, validate_asset_language, validate_csv_header,
)
from import_localize.services.unity_locale_service import (
    ChangeStats, export_change_stats, LocalePlan, UnityLocaleError, apply_plan, check_folder_selections, export_rows, import_change,
    parse_locale_csv, read_asset,
)


@dataclass(frozen=True)
class TransferPair:
    asset_path: Path
    tab_name: str
    row_count: int
    summary: str
    tab_id: int | None
    stats: ChangeStats


@dataclass
class TransferPlan:
    direction: Literal["upload", "download"]
    spreadsheet_url: str
    spreadsheet_name: str
    pairs: list[TransferPair] = field(default_factory=list)
    uploads: list[tuple[CsvBundle, ImportJob]] = field(default_factory=list, repr=False)
    files: LocalePlan = field(default_factory=lambda: LocalePlan([], {}), repr=False)


def _preview_inputs(connection, paths, role, tabs, cancel_callback):
    """Overlap fresh tab reads with local work, retaining at most one window of assets."""
    seen = set()
    pending = deque()
    stopped = Event()

    def cancelled():
        return stopped.is_set() or bool(cancel_callback and cancel_callback())

    def finish_next():
        asset, key, tab, future = pending.popleft()
        if future is None:
            return asset, key, tab, None
        while not future.done():
            sheets._check_cancel(cancel_callback)
            wait((future,), timeout=sheets.GOOGLE_CANCEL_POLL_SECONDS)
        return asset, key, tab, future.result()

    limit = sheets.MAX_PARALLEL_EXPORT_DOWNLOADS
    pool = ThreadPoolExecutor(max_workers=limit, thread_name_prefix="sheet-preview")
    try:
        for path in paths:
            sheets._check_cancel(cancel_callback)
            asset = read_asset(Path(path))
            try:
                key = validate_asset_language(asset.path, asset.languages)
            except TransferFileError as exc:
                raise UnityLocaleError(str(exc)) from exc
            code = asset.languages[0]["Code"]
            if key in seen:
                raise UnityLocaleError(f"Nhiều asset có cùng mã {code}. Chỉ chọn một asset cho mỗi ngôn ngữ.")
            seen.add(key)
            matches = tabs.get(key, [])
            if len(matches) > 1:
                raise UnityLocaleError(f"Nhiều tab {role}_ có cùng mã {code}: " + ", ".join(t.title for t in matches))
            tab = matches[0] if matches else None
            if tab is None and role == "export":
                raise UnityLocaleError(f"{asset.path.name}: không tìm thấy tab {role}_{code} trong {connection.spreadsheet_name}.")
            future = pool.submit(sheets.read_worksheet_csv, connection, tab, cancel_callback=cancelled) if tab else None
            pending.append((asset, key, tab, future))
            if len(pending) == limit:
                yield finish_next()
        while pending:
            yield finish_next()
    finally:
        stopped.set()
        pool.shutdown(wait=False, cancel_futures=True)


def prepare_transfer(direction, spreadsheet_url: str, asset_paths: list[Path], *,
                     value_input_option="RAW", asset_folder="", progress_callback=None,
                     cancel_callback=None, annotations=None, mapping_path=None) -> TransferPlan:
    if direction not in ("upload", "download"):
        raise ValueError("Chiều chuyển không hợp lệ.")
    if not asset_paths:
        raise UnityLocaleError("Chọn ít nhất một file locale*.asset.")
    folders = (("unity", Path(asset_folder), tuple(asset_paths)),) if asset_folder else ()
    check_folder_selections(folders)
    sheets._check_cancel(cancel_callback)
    sheets._progress(progress_callback, 0, "Đang kết nối Google Sheets…")
    connection = sheets.connect_to_spreadsheet(spreadsheet_url, cancel_callback=cancel_callback)
    plan = TransferPlan(direction, spreadsheet_url, connection.spreadsheet_name)
    plan.files.folder_selections = folders
    role = "upload" if direction == "upload" else "export"
    prefix = role + "_"
    tabs = sheets.transfer_tabs(connection, role)
    upload_targets = []
    sheets._progress(progress_callback, 0, f"Đang đọc asset và các tab {prefix}* để so sánh…")
    for i, (asset, key, tab, payload) in enumerate(_preview_inputs(connection, asset_paths, role, tabs, cancel_callback), 1):
        sheets._check_cancel(cancel_callback)
        code = asset.languages[0]["Code"]
        name = tab.title if tab else validate_worksheet_title(prefix + code)
        if direction == "upload":
            job = ImportJob((str(asset.path),), spreadsheet_url, sheet_name=name,
                            value_input_option=value_input_option)
            rows = export_rows(asset, annotations=annotations)
            validate_csv_header(rows[0], key, asset.path.name, language_name=asset.languages[0]["Name"])
            bundle = bundle_from_asset_rows(job, asset.path, rows, cancel_callback=cancel_callback)
            if not bundle.row_count:
                raise UnityLocaleError(f"{asset.path.name} không có dòng dữ liệu để ghi lên {name}.")
            plan.uploads.append((bundle, job))
            plan.files.sources[asset.path] = asset.original
            count = bundle.row_count
            action = "Ghi đè tab" if tab else "Tạo tab"
            summary = f"{action} {name} · {count} dòng"
            old_rows = [bundle.header]
            if tab is not None:
                if payload.decode("utf-8-sig").strip():
                    old_rows = parse_locale_csv(payload, name, ",")
                    validate_csv_header(old_rows[0], key, name, language_name=asset.languages[0]["Name"])
            removed = len(rows) - 1 - count
            if removed:
                summary += f" · bỏ {removed} dòng trùng key"
            upload_targets.append((asset.path, name, count, summary, tab.id if tab else None, old_rows, len(asset.terms)))
        else:
            rows = parse_locale_csv(payload, name, ",")
            try:
                validate_csv_header(rows[0], key, name, language_name=asset.languages[0]["Name"])
            except TransferFileError as exc:
                raise UnityLocaleError(str(exc)) from exc
            change = import_change(asset, rows, matched_language=asset.languages[0], clear_descriptions=True)
            plan.files.changes.append(change)
            stats = change.stats
            count = len(rows) - 1
            summary = "\n".join((change.summary, "Xóa Desc của tất cả key khi ghi vào Unity.", *change.warnings))
            plan.pairs.append(TransferPair(asset.path, name, count, summary, tab.id, stats))
        sheets._progress(progress_callback, i * 100 // len(asset_paths), f"Đã xem trước {name}")
    if direction == "upload":
        clean_upload_mapping(plan.uploads, mapping_path, cancel_callback)
        for target, (bundle, _) in zip(upload_targets, plan.uploads):
            path, name, count, summary, tab_id, old_rows, terms = target
            stats = export_change_stats(old_rows, [bundle.header, *bundle.rows], terms, "dòng Sheet")
            plan.pairs.append(TransferPair(path, name, count, summary, tab_id, stats))
    sheets._check_cancel(cancel_callback)
    check_folder_selections(folders)
    return plan


def apply_transfer(plan: TransferPlan, backup_root: Path, *, progress_callback=None, cancel_callback=None, log_callback=None):
    sheets._check_cancel(cancel_callback)
    if not plan.pairs:
        raise UnityLocaleError("Chưa có dữ liệu xem trước.")
    if plan.direction == "download":
        def progress(completed, total, message):
            sheets._progress(progress_callback, completed * 100 // total, message)
        # apply_plan validates the local targets, stages backups and owns rollback.
        return apply_plan(plan.files, backup_root, progress=progress)

    for path, raw in plan.files.sources.items():
        sheets._check_cancel(cancel_callback)
        if not path.is_file() or path.read_bytes() != raw:
            raise UnityLocaleError(f"{path.name} đã thay đổi. Hãy xem trước lại.")
    sheets._progress(progress_callback, 0, "Đang kiểm tra lại tab đích…")
    connection = sheets.connect_to_spreadsheet(plan.spreadsheet_url, cancel_callback=cancel_callback)
    tabs = sheets.transfer_tabs(connection, "upload")
    for pair in plan.pairs:
        matches = tabs.get(parse_tab_code(pair.tab_name, "upload"), [])
        if pair.tab_id is None and not matches:
            continue
        if len(matches) != 1 or (matches[0].id, matches[0].title) != (pair.tab_id, pair.tab_name):
            raise UnityLocaleError(f"Tab {pair.tab_name} đã thay đổi. Hãy xem trước lại.")
    sheets.validate_upload_headers(connection, [pair.tab_name for pair in plan.pairs if pair.tab_id is not None],
                                  cancel_callback=cancel_callback)
    check_folder_selections(plan.files.folder_selections)
    write_started = False

    def upload_progress(percent, message):
        nonlocal write_started
        # upload_bundles_fast starts add/resize requests after preparing all values.
        write_started |= percent >= 8
        sheets._progress(progress_callback, percent, message)

    try:
        sheets.upload_bundles_fast(connection, plan.uploads, progress_callback=upload_progress, log_callback=log_callback,
                                   cancel_callback=cancel_callback)
    except Exception as exc:
        if not write_started:
            raise
        names = ", ".join(pair.tab_name for pair in plan.pairs)
        raise sheets.GoogleServiceError(
            f"{exc}\nMột phần thay đổi có thể đã được ghi. Kiểm tra các tab {names} trước khi chạy lại."
        ) from exc
    return None
