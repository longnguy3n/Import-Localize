from PySide6.QtCore import QAbstractTableModel, QModelIndex, Qt, QTimer, Signal
from PySide6.QtGui import QColor
from PySide6.QtWidgets import (
    QAbstractItemView, QComboBox, QDialog, QHBoxLayout, QLabel, QLineEdit,
    QPushButton, QSpinBox, QTableView, QVBoxLayout,
)

from import_localize.services.desc_annotations import TEXT_LENGTH
from import_localize.services.translation_length import DEFAULT_LIMIT, audit_lengths
from .change_colors import status_colors
from .direct_sheet_dialog import TransferWorker


LEVELS = {"red": "Quá dài", "yellow": "Dài vừa", "green": "Vừa hoặc ngắn hơn", "unknown": "Chưa so được"}
COLORS = {"red": "removed", "yellow": "changed", "green": "added", "unknown": "unchanged"}


class LengthTable(QAbstractTableModel):
    headers = ("Mức độ", "Key", "Ngôn ngữ", "Ký tự EN", "Ký tự dịch", "% so với EN", "Tiếng Anh", "Bản dịch", "Desc chờ xuất")

    def __init__(self, annotations, parent):
        super().__init__(parent)
        self.annotations = annotations
        self.rows = []
        self.limit = DEFAULT_LIMIT

    def replace(self, rows, limit):
        self.beginResetModel()
        self.rows, self.limit = rows, limit
        self.endResetModel()

    def rowCount(self, parent=QModelIndex()):
        return 0 if parent.isValid() else len(self.rows)

    def columnCount(self, parent=QModelIndex()):
        return 0 if parent.isValid() else len(self.headers)

    def headerData(self, section, orientation, role):
        if orientation == Qt.Orientation.Horizontal and role == Qt.ItemDataRole.DisplayRole:
            return self.headers[section]

    def data(self, index, role):
        if not index.isValid():
            return None
        row = self.rows[index.row()]
        level = row.level(self.limit)
        if role in (Qt.ItemDataRole.BackgroundRole, Qt.ItemDataRole.ForegroundRole) and index.column() == 0:
            colors = status_colors()[COLORS[level]]
            return QColor(colors[0 if role == Qt.ItemDataRole.BackgroundRole else 1])
        if role == Qt.ItemDataRole.ToolTipRole:
            return f"{row.key} · {row.locale}\n{row.problem or LEVELS[level]}\n\nEN\n{row.english}\n\n{row.locale}\n{row.translation}"
        if role == Qt.ItemDataRole.DisplayRole:
            ratio = "—" if row.problem else f"{100 * row.translated_length / row.original_length:.1f}%"
            mark = TEXT_LENGTH if self.annotations.has(row.locale, row.key, TEXT_LENGTH) else ""
            return (row.problem or LEVELS[level], row.key, row.locale, row.original_length, row.translated_length,
                    ratio, row.english, row.translation, mark)[index.column()]


class TranslationLengthDialog(QDialog):
    log_emitted = Signal(str, str)
    desc_marks_changed = Signal()

    def __init__(self, folder, annotations, parent=None):
        super().__init__(parent)
        self.folder, self.annotations = folder, annotations
        self.worker = None
        self.rows = None
        self._closing = False
        self.setWindowTitle("Kiểm tra độ dài bản dịch")
        self.resize(1120, 650)
        self.setWindowFlag(Qt.WindowType.WindowMinMaxButtonsHint, True)
        layout = QVBoxLayout(self)
        limits = QHBoxLayout()
        limits.addWidget(QLabel("Xanh ≤ 100% EN   ·   Vàng đến ngưỡng đỏ   ·   Đỏ khi vượt"))
        self.limit = QSpinBox()
        self.limit.setRange(101, 1000)
        self.limit.setSuffix("% EN")
        self.limit.setValue(DEFAULT_LIMIT)
        self.limit.setAccessibleName("Ngưỡng độ dài so với tiếng Anh")
        limits.addWidget(self.limit)
        limits.addStretch()
        self.scan_button = QPushButton("Kiểm tra lại")
        limits.addWidget(self.scan_button)
        layout.addLayout(limits)
        note = QLabel("So số ký tự theo cùng key. App bỏ qua thẻ định dạng thông dụng và tính mỗi placeholder như {0} là một ký tự.")
        note.setWordWrap(True)
        layout.addWidget(note)
        filters = QHBoxLayout()
        self.level = QComboBox()
        self.level.addItem("Tất cả mức độ", "")
        for code, name in LEVELS.items():
            self.level.addItem(name, code)
        self.locale = QComboBox()
        self.locale.addItem("Tất cả ngôn ngữ", "")
        self.search = QLineEdit()
        self.search.setPlaceholderText("Tìm key hoặc nội dung…")
        self.search.setClearButtonEnabled(True)
        filters.addWidget(self.level)
        filters.addWidget(self.locale)
        filters.addWidget(self.search, 1)
        layout.addLayout(filters)
        self.status = QLabel()
        self.status.setWordWrap(True)
        layout.addWidget(self.status)
        self.model = LengthTable(annotations, self)
        self.table = QTableView()
        self.table.setModel(self.model)
        self.table.setSelectionBehavior(QAbstractItemView.SelectionBehavior.SelectRows)
        self.table.setSelectionMode(QAbstractItemView.SelectionMode.ExtendedSelection)
        self.table.setWordWrap(False)
        self.table.verticalHeader().hide()
        for col, width in enumerate((150, 185, 84, 76, 78, 92, 210, 210, 115)):
            self.table.setColumnWidth(col, width)
        layout.addWidget(self.table)
        actions = QHBoxLayout()
        self.select_button = QPushButton("Chọn tất cả đang hiện")
        self.mark_button = QPushButton("Đánh dấu Desc")
        self.mark_button.setToolTip("Thêm Text length cho dòng đỏ hoặc vàng đã chọn khi xuất CSV hoặc lên Sheet.")
        self.unmark_button = QPushButton("Gỡ dấu độ dài")
        for button in (self.select_button, self.mark_button, self.unmark_button):
            actions.addWidget(button)
        actions.addStretch()
        self.close_button = QPushButton("Đóng")
        actions.addWidget(self.close_button)
        layout.addLayout(actions)
        self.scan_button.clicked.connect(self.scan)
        self.close_button.clicked.connect(self.reject)
        self.select_button.clicked.connect(self.table.selectAll)
        self.mark_button.clicked.connect(lambda: self.mark(True))
        self.unmark_button.clicked.connect(lambda: self.mark(False))
        self.table.selectionModel().selectionChanged.connect(self.update_actions)
        self.level.currentIndexChanged.connect(self.filter)
        self.locale.currentIndexChanged.connect(self.filter)
        self.limit.valueChanged.connect(self.filter)
        self.search_timer = QTimer(self)
        self.search_timer.setSingleShot(True)
        self.search_timer.setInterval(150)
        self.search_timer.timeout.connect(self.filter)
        self.search.textChanged.connect(lambda: self.search_timer.start())
        self.update_actions()

    def scan(self):
        if self.worker:
            return
        self.rows = None
        self.model.replace([], self.limit.value())
        self.status.setText("Đang đọc asset Unity…")
        self.worker = TransferWorker("length", lambda progress, cancel: audit_lengths(self.folder, progress, cancel), self)
        self.scan_button.setEnabled(False)
        self.update_actions()
        self.worker.progress.connect(self.progress)
        self.worker.finished.connect(self.finished_scan)
        self.worker.start()

    def progress(self, percent, text):
        self.status.setText(text)

    def finished_scan(self):
        worker, self.worker = self.worker, None
        self.scan_button.setEnabled(True)
        if worker.error:
            self.status.setText(worker.error)
            self.log_emitted.emit("WARNING", worker.error)
        else:
            self.rows = worker.result
            previous = self.locale.currentData()
            self.locale.blockSignals(True)
            self.locale.clear()
            self.locale.addItem("Tất cả ngôn ngữ", "")
            for code in sorted({row.locale for row in self.rows}):
                self.locale.addItem(code, code)
            self.locale.setCurrentIndex(max(0, self.locale.findData(previous)))
            self.locale.blockSignals(False)
            # Only fully compared, now-green rows can retire a prior warning.
            changed = False
            for row in self.rows:
                if row.level(self.limit.value()) == "green" and self.annotations.has(row.locale, row.key, TEXT_LENGTH):
                    self.annotations.set_mark(row.locale, row.key, TEXT_LENGTH, False)
                    changed = True
            if changed:
                self.desc_marks_changed.emit()
            self.filter()
            self.log_emitted.emit("INFO", f"Đã kiểm tra độ dài {len(self.rows)} cặp key/ngôn ngữ.")
        worker.deleteLater()
        if self._closing:
            super().reject()

    def reject(self):
        if self.worker:
            self._closing = True
            self.worker.requestInterruption()
        else:
            super().reject()

    def closeEvent(self, event):
        if self.worker:
            self.reject()
            event.ignore()
        else:
            super().closeEvent(event)

    def filter(self):
        if self.rows is None:
            return
        level, locale = self.level.currentData(), self.locale.currentData()
        query, limit = self.search.text().strip().casefold(), self.limit.value()
        groups = {key: [] for key in LEVELS}
        for row in self.rows:
            if (locale and row.locale != locale) or (query and not any(
                    query in value.casefold() for value in (row.key, row.english, row.translation))):
                continue
            groups[row.level(limit)].append(row)
        visible = groups[level] if level else [row for group in groups.values() for row in group]
        self.model.replace(visible, limit)
        counts = " · ".join(f"{LEVELS[k]} {len(v)}" for k, v in groups.items())
        self.status.setText(f"{counts} · Đang hiện {len(visible)} dòng")
        self.update_actions()

    def selected_rows(self):
        for span in self.table.selectionModel().selection():
            for i in range(span.top(), span.bottom() + 1):
                yield self.model.rows[i]

    def update_actions(self):
        self.select_button.setEnabled(bool(self.model.rows))
        can_add = can_remove = False
        for row in self.selected_rows():
            marked = self.annotations.has(row.locale, row.key, TEXT_LENGTH)
            can_remove |= marked
            can_add |= not marked and row.level(self.model.limit) in ("red", "yellow")
            if can_add and can_remove:
                break
        self.mark_button.setEnabled(can_add)
        self.unmark_button.setEnabled(can_remove)

    def mark(self, enabled):
        count = 0
        for row in self.selected_rows():
            if enabled and row.level(self.limit.value()) not in ("red", "yellow"):
                continue
            if self.annotations.has(row.locale, row.key, TEXT_LENGTH) != enabled:
                self.annotations.set_mark(row.locale, row.key, TEXT_LENGTH, enabled)
                count += 1
        if count:
            self.model.dataChanged.emit(self.model.index(0, 8), self.model.index(len(self.model.rows) - 1, 8))
            self.desc_marks_changed.emit()
            self.update_actions()
        self.status.setText(f"{'Đã thêm' if enabled else 'Đã gỡ'} {count} dấu Text length cho bản xuất.")
