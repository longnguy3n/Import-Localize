"""Manage pending export annotations for the active spreadsheet."""
from PySide6.QtCore import Qt, Signal
from PySide6.QtWidgets import (
    QAbstractItemView, QDialog, QHBoxLayout, QHeaderView, QLabel, QLineEdit,
    QMessageBox, QPushButton, QTreeWidget, QTreeWidgetItem, QVBoxLayout,
)


class DescMarksDialog(QDialog):
    marks_changed = Signal()

    def __init__(self, annotations, parent):
        super().__init__(parent)
        self.annotations = annotations
        self.setWindowTitle("Dấu Desc chờ xuất")
        self.resize(680, 460)
        layout = QVBoxLayout(self)
        layout.addWidget(QLabel("Các dấu đã chọn để thêm vào Desc khi xuất dữ liệu cho Sheet hiện tại."))
        self.search = QLineEdit()
        self.search.setPlaceholderText("Tìm theo key, ngôn ngữ hoặc loại dấu…")
        self.search.setAccessibleName("Tìm dấu Desc")
        self.search.setClearButtonEnabled(True)
        layout.addWidget(self.search)
        self.table = QTreeWidget()
        self.table.setHeaderLabels(["Key", "Ngôn ngữ", "Loại dấu"])
        self.table.setRootIsDecorated(False)
        self.table.setUniformRowHeights(True)
        self.table.setSelectionMode(QAbstractItemView.SelectionMode.ExtendedSelection)
        header = self.table.header()
        header.setStretchLastSection(False)
        header.setSectionResizeMode(0, QHeaderView.ResizeMode.Stretch)
        for column in (1, 2):
            header.setSectionResizeMode(column, QHeaderView.ResizeMode.ResizeToContents)
        layout.addWidget(self.table)
        self.status = QLabel()
        layout.addWidget(self.status)
        actions = QHBoxLayout()
        self.remove_button = QPushButton("Gỡ dấu đã chọn")
        self.remove_visible_button = QPushButton("Gỡ tất cả đang hiện")
        close = QPushButton("Đóng")
        for button in (self.remove_button, self.remove_visible_button, close):
            button.setAutoDefault(False)
        actions.addWidget(self.remove_button)
        actions.addWidget(self.remove_visible_button)
        actions.addStretch()
        actions.addWidget(close)
        layout.addLayout(actions)
        self.remove_button.clicked.connect(lambda: self.remove(self.table.selectedItems()))
        self.remove_visible_button.clicked.connect(self.remove_visible)
        close.clicked.connect(self.accept)
        self.table.itemSelectionChanged.connect(self.update_buttons)
        self.search.textChanged.connect(self.filter_rows)
        self.reload()

    def reload(self):
        self.table.clear()
        self.table.addTopLevelItems([QTreeWidgetItem(row) for row in self.annotations.entries()])
        self.filter_rows()

    def filter_rows(self):
        query = self.search.text().strip().casefold()
        self.table.clearSelection()
        total = self.table.topLevelItemCount()
        visible = 0
        for row in range(total):
            item = self.table.topLevelItem(row)
            match = not query or any(query in item.text(c).casefold() for c in range(3))
            item.setHidden(not match)
            visible += match
        self.status.setText(f"Đang hiện {visible} / {total} dấu Desc" if total else "Không còn dấu Desc chờ xuất.")
        self.remove_visible_button.setEnabled(bool(visible))
        self.update_buttons()

    def update_buttons(self):
        self.remove_button.setEnabled(bool(self.table.selectedItems()))

    def remove_visible(self):
        items = [self.table.topLevelItem(row) for row in range(self.table.topLevelItemCount())]
        items = [item for item in items if not item.isHidden()]
        if items and QMessageBox.question(self, "Gỡ dấu Desc",
                f"Gỡ {len(items)} dấu đang hiện khỏi bản xuất của Sheet này?",
                QMessageBox.StandardButton.Yes | QMessageBox.StandardButton.No,
                QMessageBox.StandardButton.No) == QMessageBox.StandardButton.Yes:
            self.remove(items)

    def remove(self, items):
        for item in items:
            self.annotations.set_mark(item.text(1), item.text(0), item.text(2), False)
        self.reload()
        self.marks_changed.emit()


def open_desc_marks(annotations, parent, on_changed):
    dialog = DescMarksDialog(annotations, parent)
    dialog.setAttribute(Qt.WidgetAttribute.WA_DeleteOnClose)
    dialog.marks_changed.connect(on_changed)
    dialog.open()
