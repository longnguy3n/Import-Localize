"""Size Sheets value writes using the exact UTF-8 body sent on the wire."""
from dataclasses import dataclass, field
import json

from gspread.utils import rowcol_to_a1

from import_localize.app.constants import UPLOAD_MAX_CELLS_PER_RANGE, UPLOAD_MAX_ROWS_PER_RANGE


@dataclass
class WriteReceipt:
    expected_ids: dict[str, int | None] = field(default_factory=dict)
    created_ids: dict[str, int] = field(default_factory=dict)
    attempted: set[bytes] = field(default_factory=set)
    confirmed: set[bytes] = field(default_factory=set)


def _json(value):
    return json.dumps(value, ensure_ascii=False, allow_nan=False, separators=(",", ":")).encode("utf-8")


@dataclass
class ValueBlock:
    title: str
    row: int
    column: int
    values: list[list]

    @property
    def address(self):
        first = rowcol_to_a1(self.row, self.column)
        last = rowcol_to_a1(self.row + len(self.values) - 1, self.column + len(self.values[0]) - 1)
        return "'" + self.title.replace("'", "''") + f"'!{first}:{last}"

    def divide(self):
        if len(self.values) > 1:
            mid = len(self.values) // 2
            return (ValueBlock(self.title, self.row, self.column, self.values[:mid]),
                    ValueBlock(self.title, self.row + mid, self.column, self.values[mid:]))
        row = self.values[0]
        if len(row) > 1:
            mid = len(row) // 2
            return (ValueBlock(self.title, self.row, self.column, [row[:mid]]),
                    ValueBlock(self.title, self.row, self.column + mid, [row[mid:]]))
        return ()

    def encoded(self, budget):
        body = _json({"range": self.address, "values": self.values})
        if len(body) <= budget:
            yield self, body
            return
        parts = self.divide()
        if not parts:
            raise ValueError(f"Ô {self.address} vượt giới hạn {budget} byte.")
        for part in parts:
            yield from part.encoded(budget)


def value_blocks(title, values):
    width = max((len(row) for row in values), default=0)
    if not width:
        return
    step = min(UPLOAD_MAX_ROWS_PER_RANGE, max(1, UPLOAD_MAX_CELLS_PER_RANGE // width))
    for start in range(0, len(values), step):
        # Empty columns in ragged rows must erase the previous cell on overwrite.
        rows = [row + [""] * (width - len(row)) for row in values[start:start + step]]
        yield ValueBlock(title, start + 1, 1, rows)


def write_batches(option, blocks, limit):
    prefix = b'{"valueInputOption":' + _json(option) + b',"data":['
    budget = limit - len(prefix) - 2
    current, encoded = [], []
    size = 0
    for block in blocks:
        for part, body in block.encoded(budget):
            if current and size + 1 + len(body) > budget:
                yield current, prefix + b",".join(encoded) + b"]}"
                current, encoded, size = [], [], 0
            size += len(body) + int(bool(current))
            current.append(part)
            encoded.append(body)
    if current:
        yield current, prefix + b",".join(encoded) + b"]}"


def raw_values_match(blocks, sheets):
    """Compare entered types and values, including omitted trailing empty cells."""
    grids = {(sheet["properties"]["title"], grid.get("startRow", 0) + 1, grid.get("startColumn", 0) + 1): grid
             for sheet in sheets for grid in sheet.get("data", [])}
    for block in blocks:
        grid = grids.get((block.title, block.row, block.column))
        if grid is None:
            return False
        rows = grid.get("rowData", [])
        for i, row in enumerate(block.values):
            cells = rows[i].get("values", []) if i < len(rows) else []
            for j, value in enumerate(row):
                entered = cells[j].get("userEnteredValue", {}) if j < len(cells) else {}
                if value == "" and not entered:
                    continue
                kind = {bool: "boolValue", str: "stringValue"}.get(type(value), "numberValue")
                if entered != {kind: value}:
                    return False
    return True
