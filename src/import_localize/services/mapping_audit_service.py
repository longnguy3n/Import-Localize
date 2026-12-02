"""Read-only DG v2 terminology audit. Ambiguous prose remains a review item.

Implements the contract in DG/support/mapping.README.txt. The external project
supplies data only: no scripts, historical audits or pending decisions execute.
"""
from __future__ import annotations

import csv
import json
import re
import unicodedata
from collections import defaultdict
from concurrent.futures import CancelledError
from dataclasses import dataclass, field
from functools import lru_cache
from pathlib import Path

from import_localize.app.paths import ASSETS_DIR
from .audit_csv_source import audit_reader
from .desc_annotations import locales_for_table
from .transfer_files import scan_folder, validate_asset_language
from .unity_locale_service import read_asset, term_translations

CORE_LOCALES = ("en", "vi", "pt-BR")
PROTECTED = re.compile(r"<[^>]*>|\{[^{}]*\}|(?<!\w)[A-Za-z][A-Za-z0-9]*(?:_[A-Za-z0-9]+)+(?!\w)")


def normalize(text: str) -> str:
    return " ".join(unicodedata.normalize("NFC", text).casefold().replace("’", "'").split())


def _chunks(text):
    return [normalize(chunk) for chunk in PROTECTED.split(text) if chunk.strip()]


@lru_cache(maxsize=8192)
def _label_key(text):
    # Ignore presentation tags, but placeholders (including format specifiers)
    # are part of the label and must retain their spelling, order and position.
    visible = re.sub(r"<[^>]*>", " ", text)
    return normalize(visible), tuple(re.findall(r"\{[^{}]*\}", visible))


CJK_LETTERS = r"\u3040-\u30ff\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff\uff66-\uff9f\U00020000-\U0002fa1f"


@lru_cache(maxsize=8192)
def _target_pattern(term, locale):
    if locale in ("ja", "zh-CN", "zh-TW"):
        # Kana and Han usually have no spaces between words. A Latin name may
        # touch a particle, but must still be distinct from a longer Latin word.
        word = rf"[^\W{CJK_LETTERS}]"
        left = "" if re.fullmatch(f"[{CJK_LETTERS}]", term[0]) else f"(?<!{word})"
        right = "" if re.fullmatch(f"[{CJK_LETTERS}]", term[-1]) else f"(?!{word})"
        return re.compile(left + re.escape(term) + right)
    return re.compile(r"(?<!\w)" + re.escape(term) + r"(?!\w)")


def _contains(text, term, locale):
    pattern = _target_pattern(normalize(term), locale)
    return any(pattern.search(chunk) for chunk in _chunks(text))


@dataclass(frozen=True)
class MappingIssue:
    path: Path
    line: int
    key: str
    locale: str
    source: str
    actual: str
    expected: str
    reason: str
    status: str
    whole_label: bool = False


@dataclass
class MappingReport:
    mapping_path: Path
    files: list[Path] = field(default_factory=list)
    issues: list[MappingIssue] = field(default_factory=list)
    errors: dict[str, str] = field(default_factory=dict)
    checked_cells: int = 0
    unmapped_cells: int = 0
    records: list[MappingRecord] = field(default_factory=list)
    verified_cells: set[tuple[str, str, str]] = field(default_factory=set)

    @property
    def wrong_keys(self) -> set[str]:
        return {issue.key for issue in self.issues if issue.status == "wrong"}

    @property
    def affected_files(self) -> list[Path]:
        return list(dict.fromkeys(issue.path for issue in self.issues))


def _validate(value, schema, root, location="mapping"):
    """Bounded validation of our bundled schema, never external schema code."""
    if "$ref" in schema:
        target = root
        for part in schema["$ref"].split("/")[1:]:
            target = target[part]
        return _validate(value, target, root, location)
    types = {"object": dict, "array": list, "string": str, "boolean": bool}
    if "type" in schema and type(value) is not types[schema["type"]]:
        raise ValueError(f"{location}: sai kiểu dữ liệu")
    if "const" in schema and (type(value) is not type(schema["const"]) or value != schema["const"]):
        raise ValueError(f"{location}: giá trị/cấu hình chưa được hỗ trợ")
    if "enum" in schema and value not in schema["enum"]:
        raise ValueError(f"{location}: giá trị không hợp lệ")
    if isinstance(value, dict):
        if set(schema.get("required", [])) - value.keys():
            raise ValueError(f"{location}: thiếu trường bắt buộc")
        props = schema.get("properties", {})
        if schema.get("additionalProperties") is False and value.keys() - props.keys():
            raise ValueError(f"{location}: trường chưa được hỗ trợ")
        for name in value.keys() & props.keys():
            _validate(value[name], props[name], root, f"{location}.{name}")
        extra_schema = schema.get("additionalProperties")
        if isinstance(extra_schema, dict):
            for name in value.keys() - props.keys():
                _validate(value[name], extra_schema, root, f"{location}.{name}")
    elif isinstance(value, list):
        if len(value) < schema.get("minItems", 0):
            raise ValueError(f"{location}: danh sách rỗng")
        if schema.get("uniqueItems") and len({json.dumps(v, sort_keys=True) for v in value}) != len(value):
            raise ValueError(f"{location}: giá trị trùng")
        for index, item in enumerate(value):
            if "items" in schema:
                _validate(item, schema["items"], root, f"{location}[{index}]")
    elif isinstance(value, str):
        if len(value) < schema.get("minLength", 0) or ("pattern" in schema and not re.search(schema["pattern"], value)):
            raise ValueError(f"{location}: chuỗi không hợp lệ")


def load_mapping(path: Path) -> dict:
    data = json.loads(Path(path).read_text(encoding="utf-8-sig"))
    if not isinstance(data, dict) or data.get("schema_version") != "2.0.0":
        raise ValueError("Chỉ hỗ trợ mapping schema_version 2.0.0")
    schema = json.loads((ASSETS_DIR / "mapping.schema.json").read_text(encoding="utf-8"))
    _validate(data, schema, schema)
    ids = [e["id"] for e in data["entries"]]
    if len(ids) != len(set(ids)):
        raise ValueError("Mapping chứa ID trùng")
    locales = set(data["locales"])
    if not locales.issuperset(CORE_LOCALES):
        raise ValueError("mapping.locales: thiếu en, vi hoặc pt-BR")
    translation_sets = set()
    for entry in data["entries"]:
        translations = entry["translations"]
        used = set(translations) | entry["aliases"].keys() | {v["locale"] for v in entry["variants"] + entry["rejected"]}
        if not used <= locales:
            raise ValueError(f"{entry['id']}: ngôn ngữ chưa khai báo trong mapping.locales")
        signature = tuple(translations[code] for code in CORE_LOCALES)
        if signature in translation_sets:
            raise ValueError("Mapping chứa bản dịch chuẩn trùng toàn bộ")
        translation_sets.add(signature)
        if entry["translations"]["en"].endswith(" +") or any("_plus_" in key for key in entry["keys"]):
            raise ValueError("Mapping lưu bản nâng cấp thay vì dùng derivation_rules")
        for locale in used:
            terms = ([translations[locale]] if locale in translations else []) + entry["aliases"].get(locale, [])
            if any(not normalize(t) or t != t.strip() or t != unicodedata.normalize("NFC", t) for t in terms):
                raise ValueError(f"Mapping có thuật ngữ rỗng/chưa chuẩn hóa: {entry['id']}")
    for rule in [*data["key_overrides"], *data["abbreviations"]]:
        if rule["entry_id"] not in ids:
            raise ValueError(f"Mapping tham chiếu ID không tồn tại: {rule['entry_id']}")
    for rule in data["abbreviations"]:
        if not rule["expansions"].keys() <= locales:
            raise ValueError("Mapping có viết tắt dùng ngôn ngữ chưa khai báo trong mapping.locales")
    for name in ("key_overrides", "derivation_rules"):
        rule_ids = [r["id"] for r in data[name]]
        if len(rule_ids) != len(set(rule_ids)):
            raise ValueError(f"Mapping có rule ID trùng trong {name}")
    if any(r["key_suffix"] == r["base_key_suffix"] for r in data["derivation_rules"]):
        raise ValueError("Derivation rule phải dẫn tới key gốc khác")
    return data


class MappingIndex:
    def __init__(self, data):
        self.data = data
        self.by_id = {entry["id"]: entry for entry in data["entries"]}
        self.by_key = defaultdict(set)
        self.terms = {}
        self.labels = {}
        for locale in data["locales"]:
            index = defaultdict(set)
            labels = defaultdict(set)
            for entry in data["entries"]:
                terms = entry["aliases"].get(locale, [])
                if locale in entry["translations"]:
                    terms = [entry["translations"][locale], *terms]
                for text in terms:
                    index[normalize(text)].add(entry["id"])
                    labels[_label_key(text)].add(entry["id"])
            self.labels[locale] = labels
            self.terms[locale] = [(term, re.compile(r"(?<!\w)" + re.escape(term) + r"(?!\w)"), ids)
                                  for term, ids in index.items()]
        for entry in data["entries"]:
            for key in entry["keys"]:
                self.by_key[key].add(entry["id"])

    def for_key(self, key):
        overrides = {r["entry_id"] for r in self.data["key_overrides"] if r["value"] in key}
        if overrides:
            return overrides, "", True
        suffix = ""
        for rule in self.data["derivation_rules"]:
            if key.startswith(rule["key_prefix"]) and key.endswith(rule["key_suffix"]):
                key = key[:-len(rule["key_suffix"])] + rule["base_key_suffix"]
                suffix = rule["output_suffix"]
                break
        return self.by_key.get(key, set()), suffix, False

    def find_terms(self, text, locale):
        results = []
        for chunk in _chunks(text):
            matches = [(m.start(), m.end(), term, ids) for term, pattern, ids in self.terms[locale]
                       for m in pattern.finditer(chunk)]
            selected = []
            for start, end, term, ids in sorted(matches, key=lambda m: (-(m[1]-m[0]), m[0], m[2])):
                if not any(start < b and end > a for a, b, _, _ in selected):
                    selected.append((start, end, term, ids))
            results.extend((term, ids) for _, _, term, ids in sorted(selected))
        return results


def _family(path):
    # Never pair upload with export or unrelated spreadsheets/directories.
    if path.suffix.casefold() == ".asset" and path.stem.casefold().startswith("locale_"):
        return (str(path.parent).casefold(), "unity")
    match = re.fullmatch(r"(.*?)(export|upload)_[a-z]{2,3}(?:[-_][a-z0-9]+)*", path.stem, re.IGNORECASE)
    return (str(path.parent).casefold(), *(part.casefold() for part in match.groups())) if match else (str(path),)


@dataclass
class MappingRecord:
    path: Path
    line: int
    key: str
    values: dict[str, str]
    family: tuple


def mapping_asset_paths(folder):
    result = scan_folder(folder, "unity")
    if result.issues:
        raise ValueError("\n".join(result.issues))
    return list(result.paths)


def _read_asset_records(path, locales, cancel_callback, keys, skip_unmapped):
    asset = read_asset(path)
    code = validate_asset_language(path, asset.languages)
    locale = next((name for name in locales if name.casefold() == code), None)
    if locale is None:
        if skip_unmapped:
            return []
        raise ValueError(f"{path.name}: mã {code} chưa có trong mapping.locales.")
    family = _family(path)
    records = []
    for position, term in enumerate(asset.terms, 1):
        if cancel_callback and cancel_callback():
            raise CancelledError()
        for key, values in term_translations(term, asset.specialization_rows):
            key = key.replace("\\n", "\n")
            if not key:
                raise ValueError(f"{path.name} · Term {position}: thiếu key.")
            if keys is None or key in keys:
                records.append(MappingRecord(path, position, key, {locale: values[0].replace("\\n", "\n")}, family))
    return records


def _read_csv(path, locales, cancel_callback, data, skip_unmapped_tables):
    rows = []
    with audit_reader(path, data) as reader:
        headers = next(reader, [])
        keys = [i for i, h in enumerate(headers) if h.strip().casefold() in ("key", "term", "technical key")]
        if len(keys) != 1:
            raise ValueError("CSV cần đúng một cột Key / Term / Technical Key")
        canonical = {code.casefold(): code for code in locales}
        columns = [(i, canonical[code]) for i, h in enumerate(headers) if i != keys[0]
                   for code in locales_for_table([h]) if code in canonical]
        if not columns:
            if skip_unmapped_tables:
                return []
            raise ValueError("Không có cột ngôn ngữ thuộc mapping: " + ", ".join(locales))
        if len({code for _, code in columns}) != len(columns):
            raise ValueError("CSV có nhiều cột cùng ngôn ngữ; cần chọn một bản nguồn rõ ràng")
        family = _family(path)
        while True:
            if cancel_callback and cancel_callback():
                raise CancelledError()
            line = reader.line_num + 1
            row = next(reader, None)
            if row is None:
                break
            if not row or not any(row):
                continue
            if len(row) != len(headers):
                raise ValueError(f"Dòng {line}: số cột khác tiêu đề")
            key = row[keys[0]]
            if not key:
                raise ValueError(f"Dòng {line}: thiếu key")
            rows.append(MappingRecord(path, line, key, {locale: row[i] for i, locale in columns}, family))
    return rows


def _audit_cell(index, row, locale, actual, source_locale, source, source_problem, find_terms):
    hints, suffix, override = index.for_key(row.key)
    source_label = _label_key(source)
    exact = index.labels[source_locale].get(source_label, set()) if source else set()
    # A key attached to a description only resolves entity context. It is never
    # permission to replace the description with the entity's short name.
    # Even *_title can be contextual: e.g. "Equipment Design" references the
    # Equipment entry, and "Relic Name Fragment" references the relic name.
    if suffix and source:
        derived = {i for i in hints if any(source_label == _label_key(term + suffix)
                   for term in [index.by_id[i]["translations"].get(source_locale),
                                *index.by_id[i]["aliases"].get(source_locale, [])] if term)}
        exact = derived or exact
    override_label = override and source_locale == "en" and row.key.endswith(("_title", "_name")) and any(
        r["value"] in row.key and source_label == _label_key(r["value"].replace("_", " "))
        for r in index.data["key_overrides"])
    label = bool(override_label or exact)
    if label:
        found = [("", hints if override_label else exact)]
    else:
        found = find_terms(source, source_locale) if source else []
    if not found:
        if source_problem and locale != source_locale:
            return [("review", "", source_problem)], False, False
        return [], False, False

    issues, checked = [], False
    matched_forms = defaultdict(list)
    for matched, candidates in found:
        if override and hints and source_locale == "en" and any(
                r["value"] in row.key and normalize(r["value"].replace("_", " ")) == matched
                for r in index.data["key_overrides"]):
            candidates = hints
        contextual = candidates & hints
        chosen = contextual or candidates
        matched_forms[frozenset(chosen)].append(matched)
    for chosen, forms in matched_forms.items():
        matched = forms[0]
        if any(locale not in index.by_id[i]["translations"] for i in chosen):
            issues.append(("review", "", f"Mapping chưa đủ bản dịch chuẩn {locale} cho “{matched or source}”."))
            continue
        options = list(dict.fromkeys(index.by_id[i]["translations"][locale] + (suffix if label else "") for i in sorted(chosen)))
        expected = " | ".join(options)
        source_term = source if label else matched
        checked = True
        if len(chosen) != 1 or (any(index.by_id[i]["context_required"] for i in chosen) and not chosen & hints):
            present = [term for term in options if (_label_key(actual) == _label_key(term) if label else _contains(actual, term, locale))]
            evidence = ("Bản dịch khớp “" + "”, “".join(present) + "”" if present
                        else "Bản dịch chưa khớp phương án nào")
            issues.append(("review", expected, f"Nguồn “{source_term}”. {evidence}. Cần ngữ cảnh để xác nhận nghĩa."))
            continue
        entry = index.by_id[next(iter(chosen))]
        expected = entry["translations"][locale] + (suffix if label else "")
        if label and locale == source_locale and any(
                source_label == _label_key(alias + suffix) for alias in entry["aliases"].get(locale, [])):
            continue
        if label and (source_label[1] or _label_key(expected)[1]):
            if _label_key(actual) != _label_key(expected):
                issues.append(("wrong", expected, f"Nguồn “{source_term}”. Mẫu hiện tại “{actual}” khác mẫu chuẩn “{expected}”."))
            continue
        correct = _label_key(actual) == _label_key(expected) if label else _contains(actual, expected, locale)
        variants = [v for v in entry["variants"] if v["locale"] == locale and _contains(actual, v["text"], locale)]
        rejected = [r for r in entry["rejected"] if r["locale"] == locale and any(_contains(actual, f, locale) for f in r["forms"])]
        if rejected:
            definite = any(not r["condition"] for r in rejected)
            matches = [f"“{form}”" + (f" ({r['condition']})" if r["condition"] else "")
                       for r in rejected for form in r["forms"] if _contains(actual, form, locale)]
            issues.append(("wrong" if definite else "review", expected,
                           f"Nguồn “{source_term}”. Bản dịch dùng dạng bị loại: " + ", ".join(matches)))
        elif correct:
            continue
        elif variants:
            issues.append(("review", expected, f"Nguồn “{source_term}”. Bản dịch dùng biến thể: " + "; ".join(
                f"“{v['text']}” ({v['condition'] or 'cần xác định ngữ cảnh'})" for v in variants)))
        elif not actual.strip():
            issues.append(("wrong", expected, f"Nguồn “{source_term}”. Ô bản dịch đang trống."))
        elif label:
            issues.append(("wrong", expected, f"Nguồn “{source_term}”. Nhãn hiện tại “{actual}” khác nhãn chuẩn “{expected}”."))
        else:
            if source_locale == "en" and locale != "en":
                english_names = [entry["translations"]["en"], *entry["aliases"].get("en", [])]
                retained = next((name for name in english_names if normalize(name) in forms and _contains(actual, name, locale)), None)
                if retained:
                    issues.append(("wrong", expected, f"Bản dịch còn tên tiếng Anh “{retained}” và thiếu tên chuẩn {locale} “{expected}”."))
                    continue
            aliases = [form for form in entry["aliases"].get(locale, []) if _contains(actual, form, locale)]
            observed = " Tìm thấy cách viết “" + "”, “".join(aliases) + "”." if aliases else ""
            issues.append(("review", expected, f"Nguồn có “{source_term}”. Chưa tìm thấy “{expected}” trong bản dịch."
                           + observed + " Cần kiểm tra cách diễn đạt trong câu."))
    return issues, checked, label


def audit_mapping(mapping_path: Path, csv_paths: list[Path], progress_callback=None, cancel_callback=None, *, sources=None,
                  skip_unmapped_tables=False, asset_keys=None) -> MappingReport:
    mapping_path = Path(mapping_path).expanduser().resolve()
    index = MappingIndex(load_mapping(mapping_path))
    locales = index.data["locales"]
    source_order = ["en", *(code for code in locales if code != "en")]
    find_terms = lru_cache(maxsize=8192)(index.find_terms)
    report = MappingReport(mapping_path)
    rows = []
    paths = sources if sources is not None else dict.fromkeys(Path(p).expanduser().resolve() for p in csv_paths)
    for path in paths:
        if cancel_callback and cancel_callback():
            raise CancelledError()
        report.files.append(path)
        try:
            if sources is None and path.suffix.casefold() == ".asset":
                if progress_callback:
                    progress_callback(len(report.files) - 1, len(paths), f"Đang đọc {path.name}")
                rows.extend(_read_asset_records(path, locales, cancel_callback, asset_keys, skip_unmapped_tables))
            else:
                rows.extend(_read_csv(path, locales, cancel_callback, sources[path] if sources is not None else None, skip_unmapped_tables))
        except (OSError, UnicodeError, ValueError, csv.Error, RuntimeError) as exc:
            if isinstance(exc, CancelledError):
                raise
            report.errors[str(path)] = str(exc)
    report.records = rows
    sources = defaultdict(set)
    for row in rows:
        for locale, value in row.values.items():
            if value.strip():
                sources[row.family, row.key, locale].add(value)
    total = sum(len(row.values) for row in rows)
    done = 0
    unresolved = set()
    if progress_callback:
        progress_callback(0, total, "Đang đối chiếu mapping")
    for row in rows:
        if cancel_callback and cancel_callback():
            raise CancelledError()
        source_locale, source, source_problem = "en", "", "Thiếu bản nguồn English cùng nhóm file/key; chưa đủ dữ liệu đối chiếu"
        for candidate in source_order:
            if candidate in row.values and row.values[candidate].strip():
                source_locale, source, source_problem = candidate, row.values[candidate], ""
                break
            values = sources[row.family, row.key, candidate]
            if values:
                source_locale = candidate
                if len(values) == 1:
                    source, source_problem = next(iter(values)), ""
                else:
                    source_problem = f"Có nhiều bản nguồn {candidate} khác nhau cho cùng key; chưa chọn bản để đối chiếu"
                break
        for locale, actual in row.values.items():
            # Self-source monolingual prose cannot establish that a translation
            # omitted a term. Only key-bound labels can be checked that way.
            self_source = len(row.values) == 1 and locale != "en" and source_locale == locale
            found, checked, label = _audit_cell(index, row, locale, actual, source_locale, source,
                                                source_problem, find_terms)
            if self_source and (not checked or not index.for_key(row.key)[0]):
                found = [("review", "", "Thiếu bản nguồn English cùng nhóm file/key; chưa đủ dữ liệu đối chiếu")]
                checked = False
            report.checked_cells += int(checked)
            cell = (locale, row.key, actual)
            if checked and not found:
                report.verified_cells.add(cell)
            else:
                unresolved.add(cell)
            report.unmapped_cells += int(not checked)
            for status, expected, reason in found:
                report.issues.append(MappingIssue(row.path, row.line, row.key, locale, source, actual, expected, reason, status,
                                                  whole_label=label and status == "wrong"))
            done += 1
            if progress_callback and (done % 50 == 0 or done == total):
                progress_callback(done, total, f"{row.path.name}: {done}/{total} ô")
    report.verified_cells.difference_update(unresolved)
    return report
