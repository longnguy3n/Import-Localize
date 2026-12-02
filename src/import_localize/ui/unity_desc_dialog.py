from PySide6.QtCore import QAbstractTableModel, QModelIndex, Qt, QUrl, Signal
from PySide6.QtGui import QDesktopServices
from PySide6.QtWidgets import (
    QComboBox, QDialog, QHBoxLayout, QHeaderView, QLabel, QPushButton, QTableView, QVBoxLayout,
)

from import_localize.app.paths import USER_CONFIG_DIR
from import_localize.services.unity_desc_cleanup import prepare_desc_cleanup
from import_localize.services.unity_locale_service import apply_plan
from .direct_sheet_dialog import TransferWorker


class DescTable(QAbstractTableModel):
    headers = ("File Unity", "Key", "Desc hiện tại", "Desc sau khi gỡ")

    def __init__(self, parent):
        super().__init__(parent)
        self.rows = []

    def replace(self, rows):
        self.beginResetModel()
        self.rows = rows
        self.endResetModel()

    def rowCount(self, parent=QModelIndex()):
        return 0 if parent.isValid() else len(self.rows)

    def columnCount(self, parent=QModelIndex()):
        return len(self.headers)

    def headerData(self, section, orientation, role):
        if orientation == Qt.Orientation.Horizontal and role == Qt.ItemDataRole.DisplayRole:
            return self.headers[section]

    def data(self, index, role):
        if index.isValid() and role in (Qt.ItemDataRole.DisplayRole, Qt.ItemDataRole.ToolTipRole):
            return self.rows[index.row()][index.column()] or "(trống)"


class UnityDescDialog(QDialog):
    log_emitted = Signal(str, str)

    def __init__(self, paths, folder, parent=None):
        super().__init__(parent)
        self.paths, self.folder = tuple(paths), folder
        self.worker = self.plan = self.backup = None
        self.wrote_files = False
        self.setWindowTitle("Gỡ Desc trong Unity")
        self.resize(880, 480)
        layout = QVBoxLayout(self)
        self.mode = QComboBox()
        self.mode.addItem("Chỉ gỡ Wrong mapping và Wrong languague", True)
        self.mode.addItem("Xóa toàn bộ Desc, kể cả ghi chú", False)
        self.mode.setAccessibleName("Phạm vi gỡ Desc")
        layout.addWidget(self.mode)
        self.model = DescTable(self)
        table = QTableView()
        table.setModel(self.model)
        table.setAccessibleName("Các Desc sẽ thay đổi")
        table.verticalHeader().hide()
        table.setSelectionBehavior(QTableView.SelectionBehavior.SelectRows)
        table.horizontalHeader().setSectionResizeMode(QHeaderView.ResizeMode.Interactive)
        table.horizontalHeader().setStretchLastSection(True)
        table.setColumnWidth(0, 150)
        table.setColumnWidth(1, 200)
        table.setColumnWidth(2, 260)
        layout.addWidget(table)
        self.status = QLabel()
        self.status.setWordWrap(True)
        layout.addWidget(self.status)
        buttons = QHBoxLayout()
        layout.addLayout(buttons)
        self.backup_button = QPushButton("Mở bản sao lưu")
        self.backup_button.hide()
        self.backup_button.clicked.connect(lambda: QDesktopServices.openUrl(QUrl.fromLocalFile(str(self.backup))))
        buttons.addWidget(self.backup_button)
        buttons.addStretch()
        self.preview_button = QPushButton("Xem trước")
        self.apply_button = QPushButton("Gỡ Desc trong asset")
        self.apply_button.setProperty("primaryAction", True)
        self.apply_button.setAutoDefault(False)
        self.apply_button.setEnabled(False)
        buttons.addWidget(self.preview_button)
        buttons.addWidget(self.apply_button)
        self.preview_button.clicked.connect(self.preview)
        self.mode.currentIndexChanged.connect(self.preview)
        self.apply_button.clicked.connect(self.apply)

    def preview(self):
        if self.worker:
            return
        self.plan = None
        self.model.replace([])
        marks_only = self.mode.currentData()
        self._run("preview", lambda progress, cancel: prepare_desc_cleanup(
            self.paths, self.folder, marks_only=marks_only, progress=progress, cancelled=cancel))

    def apply(self):
        if self.worker or not self.plan or not self.plan.changes:
            return
        plan, self.plan = self.plan, None
        self._run("apply", lambda progress, cancel: apply_plan(plan, USER_CONFIG_DIR / "unity_backups",
                  progress=lambda done, total, msg: progress(done * 100 // total, msg)))

    def _run(self, operation, task):
        self.mode.setEnabled(False)
        self.apply_button.setEnabled(False)
        self.preview_button.setEnabled(False)
        self.status.setText("Đang xem trước…" if operation == "preview" else "Đang sao lưu và gỡ Desc…")
        self.worker = TransferWorker(operation, task, self)
        self.worker.progress.connect(self._progress)
        self.worker.finished.connect(self._finished)
        self.worker.start()

    def _progress(self, percent, message):
        self.status.setText(message)

    def _finished(self):
        worker, self.worker = self.worker, None
        self.mode.setEnabled(True)
        self.preview_button.setEnabled(True)
        if worker.error:
            self.status.setText(worker.error)
            self.log_emitted.emit("ERROR", worker.error)
        elif worker.operation == "preview":
            self.plan, rows = worker.result
            self.model.replace(rows)
            self.apply_button.setEnabled(bool(rows))
            self.status.setText(f"{len(rows)} bản ghi sẽ đổi trong {len(self.plan.changes)}/{len(self.paths)} file Unity."
                                if rows else f"Đã kiểm tra {len(self.paths)} file Unity. Không có Desc cần gỡ.")
        else:
            self.wrote_files = True
            self.backup = worker.result
            self.backup_button.show()
            self.status.setText(f"Đã gỡ Desc của {len(self.model.rows)} bản ghi. Bản sao lưu ở {self.backup}")
            self.log_emitted.emit("SUCCESS", self.status.text())
        worker.deleteLater()

    def reject(self):
        if not self.worker:
            super().reject()

    def closeEvent(self, event):
        if self.worker:
            event.ignore()
        else:
            super().closeEvent(event)
