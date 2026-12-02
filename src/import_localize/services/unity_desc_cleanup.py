"""Preview edits to Description scalars in the original Unity asset text."""
from concurrent.futures import CancelledError
from pathlib import Path

import yaml

from .desc_annotations import WRONG_LANGUAGE, WRONG_MAPPING
from .unity_locale_service import FileChange, LocalePlan, UnityLocaleError, check_folder_selections, read_asset


def _without_marks(text):
    marks = {WRONG_MAPPING, WRONG_LANGUAGE}
    lines = text.splitlines(keepends=True)
    kept = [line for line in lines if line.strip() not in marks]
    if kept and lines[-1].strip() in marks and not text.endswith(("\n", "\r")):
        kept[-1] = kept[-1].removesuffix("\n").removesuffix("\r")
    return "".join(kept)


def prepare_desc_cleanup(paths, folder, *, marks_only, progress=None, cancelled=None):
    paths = tuple(Path(p).resolve() for p in paths)
    plan = LocalePlan([], {}, (("unity", Path(folder), paths),))
    check_folder_selections(plan.folder_selections)
    rows = []
    for i, path in enumerate(paths):
        if cancelled and cancelled():
            raise CancelledError()
        if progress:
            progress(i * 100 // len(paths), f"Đang đọc {path.name}…")
        asset = read_asset(path)
        plan.sources[path] = asset.original
        edits = []
        for index, term in enumerate(asset.terms):
            before = term.get("Description", "")
            if not isinstance(before, str):
                raise UnityLocaleError(f"{path.name} · {term['Term']}: Description phải là văn bản.")
            after = _without_marks(before) if marks_only else ""
            if before != after:
                edits.append((index, before, after))
                rows.append((path.name, term["Term"], before, after))
        if not edits:
            continue
        start, end = asset.spans["mTerms"]
        section = asset.text[start:end]
        nodes = yaml.compose(section, Loader=getattr(yaml, "CBaseLoader", yaml.BaseLoader)).value[0][1].value
        parts = [asset.text[:start]]
        cursor = 0
        for index, before, after in edits:
            fields = [(k, v) for k, v in nodes[index].value if k.value == "Description"]
            if len(fields) != 1:
                raise UnityLocaleError(f"{path.name}: không xác định được trường Description duy nhất.")
            key, value = fields[0]
            left, right = value.start_mark.index, value.end_mark.index
            if left < max(cursor, key.end_mark.index) or section[left:left+1] == "&" or value.value != before:
                raise UnityLocaleError(f"{path.name}: không thể sửa riêng trường Description này.")
            # A block scalar includes its final line break. Keep the following
            # field on its original line when replacing it with a quoted scalar.
            replacement = yaml.safe_dump(after, default_style='"', allow_unicode=False, width=2**31-1).rstrip("\n") if after else '""'
            if section.endswith("\n", 0, right):
                replacement += "\r\n" if section[right-2:right] == "\r\n" else "\n"
            parts.extend((section[cursor:left], replacement))
            cursor = right
        parts.extend((section[cursor:], asset.text[end:]))
        encoding = "utf-8-sig" if asset.original.startswith(b"\xef\xbb\xbf") else "utf-8"
        plan.changes.append(FileChange(path, asset.original, "".join(parts).encode(encoding), f"{len(edits)} Desc"))
    return plan, rows
