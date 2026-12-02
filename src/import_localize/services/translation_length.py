"""Compare visible character counts across the shared Unity locale files."""
from concurrent.futures import CancelledError
from dataclasses import dataclass
from functools import lru_cache
import re

from PySide6.QtCore import QTextBoundaryFinder

from .transfer_files import parse_asset_filename, scan_folder, validate_asset_language
from .unity_locale_service import read_asset, term_translations


DEFAULT_LIMIT = 130
_TAGS = re.compile(r"</?(?:b|i|u|s|color|size|alpha|font|material|mark|align|voffset|cspace|"
                   r"mspace|indent|line-indent|line-height|link|style|uppercase|lowercase|smallcaps|"
                   r"sub|sup|nobr|width|margin|pos|rotate|font-weight|gradient)(?=[\s=/>])[^<>]*>"
                   r"|<\#[\da-f]{3,8}>", re.I)
_GLYPH = re.compile(r"<(?:sprite|quad|space)(?=[\s=/>])[^<>]*>|\{(?:\d+|[\w.]+)(?:,[+-]?\d+)?(?::[^{}]*)?\}", re.I)


@lru_cache(maxsize=8192)
def visible_length(text):
    text = text.replace("\\n", "\n").replace("\r\n", "\n").replace("\r", "\n")
    text = re.sub(r"<br\s*/?>", "\n", _TAGS.sub("", text), flags=re.I)
    text = _GLYPH.sub("\ufffc", text)
    if not text.strip():
        return 0
    if text.isascii():
        return len(text)
    finder = QTextBoundaryFinder(QTextBoundaryFinder.BoundaryType.Grapheme, text)
    count = 0
    while finder.toNextBoundary() >= 0:
        count += 1
    return count


@dataclass(frozen=True, slots=True)
class LengthRow:
    key: str
    locale: str
    english: str
    translation: str
    original_length: int
    translated_length: int
    problem: str

    def level(self, limit):
        if self.problem:
            return "unknown"
        if self.translated_length <= self.original_length:
            return "green"
        if self.translated_length * 100 <= self.original_length * limit:
            return "yellow"
        return "red"


def audit_lengths(folder, progress, cancelled):
    files = scan_folder(folder, "unity")
    if files.issues:
        raise ValueError("\n".join(files.issues))
    by_code = {parse_asset_filename(p): p for p in files.paths}
    english = [code for code in by_code if code.split("-")[0] == "en"]
    source = "en" if "en" in by_code else english[0] if len(english) == 1 else None
    if not source:
        raise ValueError("Cần locale_en.asset hoặc một asset tiếng Anh duy nhất để làm nguồn đối chiếu.")
    if len(by_code) == 1:
        raise ValueError("Cần thêm ít nhất một asset bản dịch trong thư mục Unity.")

    def read_values(path):
        if cancelled():
            raise CancelledError()
        asset = read_asset(path)
        validate_asset_language(path, asset.languages)
        values = {}
        for term in asset.terms:
            if cancelled():
                raise CancelledError()
            for key, texts in term_translations(term, asset.specialization_rows):
                key = key.replace("\\n", "\n")
                text = texts[0].replace("\\n", "\n")
                if key in values and values[key] != text:
                    values[key] = None
                else:
                    values[key] = text
        return values

    progress(0, f"Đang đọc nguồn {by_code[source].name}…")
    originals = read_values(by_code[source])
    rows = []
    targets = [p for code, p in by_code.items() if code != source]
    for n, path in enumerate(targets):
        progress(n * 100 // len(targets), f"Đang đối chiếu {path.name}…")
        translations = read_values(path)
        code = parse_asset_filename(path)
        for key in sorted(originals.keys() | translations.keys()):
            if cancelled():
                raise CancelledError()
            en, target = originals.get(key), translations.get(key)
            a, b = visible_length(en or ""), visible_length(target or "")
            problem = ""
            if (key in originals and en is None) or (key in translations and target is None):
                problem = "Key trùng có nội dung khác nhau"
            elif not a:
                problem = "Thiếu nội dung tiếng Anh"
            elif not b:
                problem = "Thiếu bản dịch"
            rows.append(LengthRow(key, code, en or "", target or "", a, b, problem))
    return rows
