"""Snapshot a direct Unity/Sheet transfer, then apply exactly the reviewed rows."""
from __future__ import annotations

from dataclasses import dataclass, field
from concurrent.futures import CancelledError
import hashlib
import json
from pathlib import Path
from typing import Literal

from import_localize.models.import_job import CsvBundle, ImportJob
from import_localize.services import google_service as sheets
from import_localize.services.sheet_write_batch import WriteReceipt
from import_localize.services.desc_annotations import clean_upload_mapping
from import_localize.services.csv_service import bundle_from_asset_rows, validate_worksheet_title
from import_localize.services.transfer_files import (
    TransferFileError, parse_tab_code, validate_asset_language, validate_csv_header,
)
from import_localize.services.unity_locale_service import (
    ChangeStats, export_change_stats, LocalePlan, UnityLocaleError, apply_plan, check_folder_selections, export_rows, import_change,
    read_asset, StalePreviewError,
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
    receipt: WriteReceipt = field(default_factory=WriteReceipt, repr=False)
    before_upload: dict[str, bytes] = field(default_factory=dict, repr=False)
    reusing: bool = False


def _rows_digest(rows):
    return hashlib.sha256(json.dumps(rows, ensure_ascii=False, separators=(",", ":")).encode("utf-8")).digest()


def _preview_inputs(connection, paths, role, tabs, cancel_callback, progress_callback):
    """Read four locales per request, with a single batch in flight."""
    seen = set()
    batch_size = 4
    for start in range(0, len(paths), batch_size):
        batch = []
        for path in paths[start:start + batch_size]:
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
            batch.append((asset, key, tab))
        requested = [tab for _, _, tab in batch if tab is not None]
        def report(message):
            sheets._progress(progress_callback, start * 100 // len(paths), message)
        if requested:
            report("Đang đọc " + ", ".join(tab.title for tab in requested))
        by_id = sheets.read_preview_rows(connection, requested, cancel_callback=cancel_callback, log_callback=report)
        for asset, key, tab in batch:
            yield asset, key, tab, by_id[tab.id] if tab is not None else []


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
    inputs = _preview_inputs(connection, asset_paths, role, tabs, cancel_callback, progress_callback)
    for i, (asset, key, tab, tab_rows) in enumerate(inputs, 1):
        sheets._check_cancel(cancel_callback)
        code = asset.languages[0]["Code"]
        name = tab.title if tab else validate_worksheet_title(prefix + code)
        if direction == "upload":
            plan.before_upload[name] = _rows_digest(tab_rows)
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
            old_rows = tab_rows or [bundle.header]
            if tab_rows:
                validate_csv_header(old_rows[0], key, name, language_name=asset.languages[0]["Name"])
            removed = len(rows) - 1 - count
            if removed:
                summary += f" · bỏ {removed} dòng trùng key"
            upload_targets.append((asset.path, name, count, summary, tab.id if tab else None, old_rows, len(asset.terms)))
        else:
            rows = tab_rows
            if not rows:
                raise UnityLocaleError(f"Tab {name} trống; không thể ghi vào Unity.")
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
        clean_upload_mapping(plan.uploads, mapping_path, cancel_callback, asset_folder)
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

    reusing, plan.reusing = plan.reusing, True
    for path, raw in plan.files.sources.items():
        sheets._check_cancel(cancel_callback)
        if not path.is_file() or path.read_bytes() != raw:
            raise StalePreviewError(f"{path.name} đã thay đổi. Hãy xem trước lại.")
    sheets._progress(progress_callback, 0, "Đang kiểm tra lại tab đích…")
    connection = sheets.connect_to_spreadsheet(plan.spreadsheet_url, cancel_callback=cancel_callback)
    tabs = sheets.transfer_tabs(connection, "upload")
    plan.receipt.expected_ids = {pair.tab_name: pair.tab_id for pair in plan.pairs}
    existing = []
    for pair in plan.pairs:
        matches = tabs.get(parse_tab_code(pair.tab_name, "upload"), [])
        if pair.tab_id is None and not matches and not plan.receipt.attempted:
            continue
        expected_id = pair.tab_id if pair.tab_id is not None else plan.receipt.created_ids.get(pair.tab_name)
        if len(matches) != 1 or (matches[0].id, matches[0].title) != (expected_id, pair.tab_name):
            raise StalePreviewError(f"Tab {pair.tab_name} đã thay đổi. Hãy xem trước lại.")
        existing.append(matches[0])
    if reusing and not plan.receipt.attempted:
        for start in range(0, len(existing), 4):
            batch = existing[start:start + 4]
            current = sheets.read_preview_rows(connection, batch, cancel_callback=cancel_callback)
            for tab in batch:
                if plan.before_upload[tab.title] != _rows_digest(current[tab.id]):
                    raise StalePreviewError(f"Nội dung tab {tab.title} đã thay đổi. Hãy xem trước lại.")
    try:
        sheets.validate_upload_headers(connection, [tab.title for tab in existing],
                                      cancel_callback=cancel_callback)
    except TransferFileError as exc:
        raise StalePreviewError(str(exc)) from exc
    check_folder_selections(plan.files.folder_selections)
    write_started = False

    def upload_progress(percent, message):
        nonlocal write_started
        # upload_bundles_fast starts add/resize requests after preparing all values.
        write_started |= percent >= 8
        sheets._progress(progress_callback, percent, message)

    try:
        sheets.upload_bundles_fast(connection, plan.uploads, progress_callback=upload_progress, log_callback=log_callback,
                                   cancel_callback=cancel_callback, receipt=plan.receipt)
    except (StalePreviewError, CancelledError):
        raise
    except Exception as exc:
        if not write_started:
            raise
        names = ", ".join(pair.tab_name for pair in plan.pairs)
        raise sheets.GoogleServiceError(
            f"{exc}\nMột phần thay đổi có thể đã được ghi. Kiểm tra các tab {names} trước khi chạy lại."
        ) from exc
    return None
