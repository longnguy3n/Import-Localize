"""Offline integration: no Google account and no live Unity project writes."""
import os
import time

os.environ.setdefault("QT_QPA_PLATFORM", "offscreen")

from PySide6.QtCore import Qt
from PySide6.QtTest import QTest
from PySide6.QtWidgets import QPushButton

from import_localize.config.settings import AppSettings, SettingsRepository
from import_localize.services.unity_locale_service import read_asset
from import_localize.ui import unity_locale_dialog
from import_localize.ui.main_window import MainWindow
from import_localize.ui.unity_locale_dialog import UnityLocaleDialog
from test_unity_locale import ASSET


def drain(app, dialog):
    deadline = time.monotonic() + 10
    while dialog.worker is not None and time.monotonic() < deadline:
        app.processEvents()
        time.sleep(0.001)
    assert dialog.worker is None


def test_local_write_retry_reuses_snapshot_and_blocks_changed_target(app, tmp_path, monkeypatch):
    from import_localize.ui import unity_locale_dialog
    from import_localize.services.unity_locale_service import apply_plan
    asset = tmp_path / "locale_en.asset"
    asset.write_text(ASSET, encoding="utf-8")
    dest = tmp_path / "upload_en.csv"
    dialog = unity_locale_dialog.UnityLocaleDialog(AppSettings(
        unity_asset_files=[str(asset)], unity_export_csv_files=[str(dest)], unity_mode="export"))
    try:
        dialog.preview()
        drain(app, dialog)
        snapshot = dialog.plan
        def locked(*args, **kwargs):
            raise PermissionError("File đang mở")
        monkeypatch.setattr(unity_locale_dialog, "apply_plan", locked)
        dialog.apply()
        drain(app, dialog)
        assert dialog.plan is snapshot and dialog.apply_button.isEnabled()
        monkeypatch.setattr(unity_locale_dialog, "apply_plan", apply_plan)
        dest.write_text("Changed by another app")
        dialog.apply()
        drain(app, dialog)
        assert dialog.plan is None and not dialog.apply_button.isEnabled()
        assert dest.read_text() == "Changed by another app"
    finally:
        dialog.close()


def test_preview_apply_export_and_settings(app, tmp_path, monkeypatch):
    monkeypatch.setattr(unity_locale_dialog, "USER_CONFIG_DIR", tmp_path / "config")
    asset = tmp_path / "locale_en.asset"
    asset.write_text(ASSET)
    source = tmp_path / "export_en.csv"
    source.write_text("Key,Type,Desc,English\nhello,Text,,World\n", encoding="utf-8")
    settings = AppSettings(auto_check_updates=False)
    dialog = UnityLocaleDialog(settings, [source])
    dialog.show()
    dialog.set_assets([asset])
    assert not dialog.apply_button.isEnabled()
    dialog.preview_button.click()
    drain(app, dialog)
    assert dialog.apply_button.isEnabled()
    assert "1 asset Unity" in dialog.apply_button.toolTip()
    assert dialog.table.rowCount() == 1
    assert len(read_asset(asset).terms) == 2
    dialog.apply_button.click()
    drain(app, dialog)
    assert read_asset(asset).terms[0]["Languages"] == ["World"]
    assert dialog.table.item(0, 9).text() == "Đã ghi"
    assert "Đã ghi 1 asset Unity" in dialog.preview_status.text()
    assert dialog.backup_path.is_dir()
    assert not dialog.apply_button.isEnabled()
    dialog.mode_combo.setCurrentIndex(1)
    dialog.output_edit.setText(str(tmp_path))
    dialog.prefix_edit.setText("My Sheet")
    dialog.generate_destinations()
    drain(app, dialog)
    dialog.preview_button.click()
    drain(app, dialog)
    assert dialog.apply_button.isEnabled()
    dialog.prefix_edit.setText("Other Sheet")
    assert not dialog.apply_button.isEnabled()
    dialog.generate_destinations()
    drain(app, dialog)
    dialog.preview()
    drain(app, dialog)
    dialog.apply()
    drain(app, dialog)
    output = tmp_path / "Other Sheet - upload_en.csv"
    assert "hello,Text,,World" in output.read_text(encoding="utf-8-sig")
    assert "Đã ghi 1 file CSV upload" in dialog.preview_status.text()
    dialog.reject()
    assert settings.unity_export_prefix == "Other Sheet"
    assert settings.unity_locale_dir == str(tmp_path)
    repository = SettingsRepository(tmp_path / "settings.json")
    repository.save(settings)
    assert repository.load().unity_export_dir == str(tmp_path)


def test_csv_options_and_preview_errors_remain_findable(app, tmp_path):
    asset = tmp_path / "locale_en.asset"
    asset.write_text(ASSET)
    csv = tmp_path / "export_en.csv"
    csv.write_text("Key,Unknown\nhello,World\n", encoding="utf-8")
    dialog = UnityLocaleDialog(AppSettings())
    dialog.show()
    try:
        assert not dialog.preview_button.isEnabled()
        assert dialog.csv_options.isHidden()
        dialog.options_button.click()
        assert dialog.delimiter_combo.isVisible()
        assert dialog.language_check_button.isVisible()
        dialog.csv_paths = [csv]
        dialog.set_assets([asset])
        assert dialog.preview_button.isEnabled()
        assert dialog.preview_button.property("primaryAction")
        dialog.preview()
        drain(app, dialog)
        assert dialog.details.isVisible()
        assert "Không thể hoàn tất" in dialog.preview_status.text()
        assert dialog.preview_status.text().removeprefix("Không thể hoàn tất. ") in dialog.details.toPlainText()
        assert not dialog.apply_button.isEnabled()
        csv.write_text("Key,Type,Desc,English\nhello,Text,,World\n", encoding="utf-8")
        dialog.preview()
        drain(app, dialog)
        assert dialog.apply_button.isEnabled()
        assert dialog.apply_button.property("primaryAction")
        assert not dialog.preview_button.property("primaryAction")
    finally:
        dialog.reject()


def test_folder_feedback_names_both_inputs_and_missing_patterns(app, tmp_path):
    dialog = UnityLocaleDialog(AppSettings(), folder_only=True)
    try:
        assert "CSV export" in dialog.preview_status.text() and "Unity locale" in dialog.preview_status.text()
        dialog.set_folder_files("export", [], tmp_path)
        dialog.set_folder_files("unity", [], tmp_path)
        assert "export_<mã>.csv" in dialog.preview_status.text()
        assert "locale_<mã>.asset" in dialog.preview_status.text()
        assert not dialog.preview_button.isEnabled()
        dialog.mode_combo.setCurrentIndex(1)
        assert "CSV upload" in dialog.preview_status.text()
    finally:
        dialog.close()


def test_shared_toolbar_multi_selection_and_compact_rows(app, tmp_path):
    csvs = [tmp_path / f"source_{i}.csv" for i in range(6)]
    assets = [tmp_path / f"locale_{i}.asset" for i in range(6)]
    dialog = UnityLocaleDialog(AppSettings(), csvs)
    dialog.set_assets(assets)
    dialog.show()
    app.processEvents()
    left, right = dialog.source_list, dialog.target_list
    def click(view, row, modifier=Qt.KeyboardModifier.NoModifier):
        point = view.visualItemRect(view.item(row)).center()
        QTest.mouseClick(view.viewport(), Qt.MouseButton.LeftButton, modifier, point)
        app.processEvents()
    click(left, 1)
    click(left, 3, Qt.KeyboardModifier.ControlModifier)
    assert sorted(left.row(i) for i in left.selectedItems()) == [1, 3]
    dialog.up_button.click()
    assert dialog.csv_paths == [csvs[1], csvs[0], csvs[3], csvs[2], csvs[4], csvs[5]]
    assert sorted(left.row(i) for i in left.selectedItems()) == [0, 2]
    assert not dialog.up_button.isEnabled()
    dialog.down_button.click()
    assert dialog.csv_paths == csvs
    click(right, 1)
    click(right, 2, Qt.KeyboardModifier.ShiftModifier)
    assert sorted(right.row(i) for i in right.selectedItems()) == [1, 2]
    assert not left.selectedItems()
    assert "Nhận vào" in dialog.selection_label.text()
    dialog.remove_button.click()
    assert dialog.asset_paths == [assets[0], *assets[3:]]
    assert dialog.csv_paths == csvs
    dialog.clear_button.click()
    assert dialog.asset_paths == [] and dialog.csv_paths == csvs
    assert not dialog.clear_button.isEnabled()
    assert all("\n" not in left.item(i).text() for i in range(left.count()))
    assert left.visualItemRect(left.item(0)).height() == 32
    assert dialog.pair_scroll.height() <= 200
    buttons = [b.text() for b in dialog.findChildren(QPushButton)]
    for label in ("↑ Lên", "↓ Xuống", "Bỏ chọn", "Xóa hết"):
        assert buttons.count(label) == 1
    dialog.reject()


def test_preview_shows_source_destination_and_real_change_counts(app, tmp_path):
    asset = tmp_path / "locale_en.asset"
    asset.write_text(ASSET)
    source = tmp_path / "export_en.csv"
    source.write_text("Key,Type,Desc,English\n001,Text,old description,yes\nnew,Text,,new value\n")
    dialog = UnityLocaleDialog(AppSettings(), [source])
    dialog.set_assets([asset])
    dialog.preview()
    drain(app, dialog)
    assert dialog.table.columnCount() == 10
    assert source.name in dialog.table.item(0, 0).text()
    assert asset.name == dialog.table.item(0, 1).text()
    assert [dialog.table.item(0, col).text() for col in range(2, 9)] == ["2", "2", "2", "1", "1", "0", "1"]
    assert "dòng CSV" in dialog.source_metric.text()
    assert "term" in dialog.after_metric.text()
    assert dialog.table.item(0, 5).background().color() != dialog.table.item(0, 6).background().color()
    dialog.reject()


def test_error_and_close_during_work(app, tmp_path):
    dialog = UnityLocaleDialog(AppSettings())
    dialog.show()
    dialog.preview()
    drain(app, dialog)
    assert "LỖI:" in dialog.details.toPlainText()
    assert not dialog.apply_button.isEnabled()
    dialog._run(lambda: (time.sleep(0.1), tmp_path)[1], True)
    dialog.close()
    assert dialog.isVisible()
    drain(app, dialog)
    dialog.close()
    assert not dialog.isVisible()


def test_main_entry_and_busy_state(app, tmp_path, monkeypatch):
    repository = SettingsRepository(tmp_path / "config.json")
    repository.save(AppSettings(auto_check_updates=False))
    monkeypatch.setattr("import_localize.ui.main_window.SettingsRepository", lambda: repository)
    window = MainWindow()
    window.show()
    app.processEvents()
    assert window.unity_locale_button.isVisible()
    assert window.unity_locale_button.isEnabled()
    window.set_running(True)
    assert not window.unity_locale_button.isEnabled()
    window.set_running(False)
    assert window.unity_locale_button.isEnabled()
    window.close()


def test_reordering_targets_keeps_matching_import_language_and_invalidates_preview(app, tmp_path, monkeypatch):
    monkeypatch.setattr(unity_locale_dialog, "USER_CONFIG_DIR", tmp_path / "config")
    assets = [tmp_path / f"locale_{code}.asset" for code in ("en", "vi")]
    csvs = [tmp_path / f"export_{code}.csv" for code in ("en", "vi")]
    for i, (code, name) in enumerate((("en", "English"), ("vi", "Vietnamese"))):
        assets[i].write_text(ASSET.replace("English", name).replace("Code: en", "Code: " + code))
        csvs[i].write_text(f"Key,{name}\nkey,translation {i}\n")
    dialog = UnityLocaleDialog(AppSettings(), csvs)
    dialog.set_assets(assets)
    dialog.show()
    assert csvs[0].name in dialog.source_list.item(0).text()
    assert str(assets[0]) == dialog.target_list.item(0).toolTip()
    dialog.preview()
    drain(app, dialog)
    assert dialog.plan and dialog.apply_button.isEnabled()
    # Qt's internal drag-and-drop moves rows through this same model operation.
    view = dialog.target_list
    assert view.model().moveRow(view.rootIndex(), 1, view.rootIndex(), 0)
    assert dialog.asset_paths == assets[::-1]
    assert dialog.source_list.paths() == csvs[::-1]
    assert dialog.plan is None and not dialog.apply_button.isEnabled()
    assert view.item(0).text().startswith("01.")
    dialog.preview()
    drain(app, dialog)
    assert [c.path for c in dialog.plan.changes] == assets[::-1]
    dialog.apply()
    drain(app, dialog)
    assert read_asset(assets[0]).terms[0]["Languages"] == ["translation 0"]
    assert read_asset(assets[1]).terms[0]["Languages"] == ["translation 1"]
    dialog.reject()


def test_export_order_and_destinations_survive_source_moves_and_mode_switch(app, tmp_path, monkeypatch):
    monkeypatch.setattr(unity_locale_dialog, "USER_CONFIG_DIR", tmp_path / "config")
    assets = [tmp_path / "locale_en.asset", tmp_path / "locale_vi.asset"]
    assets[0].write_text(ASSET)
    assets[1].write_text(ASSET.replace("English", "Vietnamese").replace("Code: en", "Code: vi"))
    dialog = UnityLocaleDialog(AppSettings())
    dialog.set_assets(assets)
    dialog.mode_combo.setCurrentIndex(1)
    dialog.output_edit.setText(str(tmp_path))
    dialog.generate_destinations()
    drain(app, dialog)
    targets = dialog.target_list.paths()
    assert len(targets) == 2 and not any(p.exists() for p in targets)
    dialog.source_list.setCurrentRow(1)
    dialog.source_list.move_selected(-1)
    assert dialog.source_list.paths() == assets[::-1]
    assert dialog.target_list.paths() == targets[::-1]
    dialog.mode_combo.setCurrentIndex(0)
    dialog.mode_combo.setCurrentIndex(1)
    assert dialog.target_list.paths() == targets[::-1]
    assert dialog.source_list.paths() == assets[::-1]
    dialog.preview()
    drain(app, dialog)
    dialog.apply()
    drain(app, dialog)
    assert "English" in targets[0].read_text(encoding="utf-8-sig").splitlines()[0]
    assert "Vietnamese" in targets[1].read_text(encoding="utf-8-sig").splitlines()[0]
    dialog.target_list.setCurrentRow(0)
    dialog.target_list.remove_selected()
    assert len(dialog.export_paths) == 1
    assert dialog.source_list.height() == dialog.target_list.height()
    dialog.preview()
    drain(app, dialog)
    assert dialog.plan is None and "thiếu file đích" in dialog.details.toPlainText()
    dialog.reject()


def test_folder_roles_generate_missing_targets_and_require_clean_scan(app, tmp_path):
    asset = tmp_path / "locale_pt_BR.asset"
    asset.write_text(ASSET.replace("English", "Portuguese/Brazil").replace("Code: en", "Code: pt-BR"))
    dialog = UnityLocaleDialog(AppSettings(unity_mode="export", unity_export_prefix="Test"))
    try:
        dialog.set_folder_files("unity", [asset], tmp_path)
        dialog.set_folder_files("upload", [], tmp_path, issues=("Trùng mã pt-br",))
        assert not dialog.preview_button.isEnabled()
        assert "Trùng mã" in dialog.pair_status.text()
        dialog.set_folder_files("upload", [], tmp_path)
        target = tmp_path / "upload_pt-BR.csv"
        assert dialog.target_list.paths() == [target] and not target.exists()
        assert dialog.output_edit.isReadOnly() and not dialog.target_choose_button.isEnabled()
        dialog.preview_button.click()
        drain(app, dialog)
        assert dialog.plan.changes[0].path == target
        source = tmp_path / "Test - export_pt-BR.csv"
        source.write_text("Key,Portuguese (Brazil)\na,Oi\n")
        dialog.set_folder_files("export", [source], tmp_path)
        dialog.mode_combo.setCurrentIndex(0)
        dialog.preview_button.click()
        drain(app, dialog)
        assert dialog.plan and dialog.plan.changes[0].path == asset
        assert b"Portuguese/Brazil" in dialog.plan.changes[0].after
    finally:
        dialog.reject()
