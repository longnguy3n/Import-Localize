"""Frozen application startup check, isolated from user settings and Google."""
from __future__ import annotations

import json
import os
import tempfile
import time
import traceback
from pathlib import Path


def check_tls_context() -> None:
    """Exercise the requests/urllib3 TLS path without needing network access."""
    import ssl
    import certifi
    from urllib3.util.ssl_ import create_urllib3_context

    context = create_urllib3_context()
    context.load_verify_locations(cafile=certifi.where())
    assert context.verify_mode == ssl.CERT_REQUIRED
    assert context.check_hostname
    assert context.cert_store_stats()["x509_ca"] > 0
    context.wrap_bio(ssl.MemoryBIO(), ssl.MemoryBIO(), server_hostname="oauth2.googleapis.com")


def run_https_self_test(report_path: str) -> int:
    """Read public Google endpoints; never load credentials or modify Sheets."""
    report = {"status": "failed", "checks": []}
    try:
        import requests

        check_tls_context()
        report["tls_context"] = True
        with requests.Session() as session:
            for url, statuses in (
                ("https://accounts.google.com/.well-known/openid-configuration", {200}),
                ("https://oauth2.googleapis.com/token", {404, 405}),
            ):
                response = session.get(url, timeout=(10, 20), allow_redirects=False)
                report["checks"].append({"url": url, "status_code": response.status_code})
                assert response.status_code in statuses, f"Unexpected HTTP {response.status_code}: {url}"
        report["status"] = "ok"
    except Exception:
        report["error"] = traceback.format_exc()
    Path(report_path).write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")
    return 0 if report["status"] == "ok" else 1


def run_self_test(report_path: str) -> int:
    report = {"status": "failed"}
    try:
        with tempfile.TemporaryDirectory(prefix="import-localize-self-test-") as directory:
            os.environ["APPDATA"] = directory
            os.environ["XDG_CONFIG_HOME"] = directory
            from PySide6.QtCore import qVersion
            from PySide6.QtGui import QPalette
            from import_localize.app.bootstrap import create_application
            from import_localize.ui.uu_theme import color
            from import_localize.ui.main_window import MainWindow
            from import_localize.ui.csv_compare_dialog import ComparisonModel
            from import_localize.services.csv_compare_service import compare_csv_files
            from import_localize.ui.unity_locale_dialog import UnityLocaleDialog
            from import_localize.ui.locale_duplicate_dialog import LocaleDuplicateDialog
            from import_localize.services.locale_duplicate_service import scan_duplicates
            from import_localize.services.unity_locale_service import (
                prepare_export, prepare_import_pairs, apply_plan, read_asset,
            )

            check_tls_context()
            app = create_application(["Import_Localize self-test"])
            window = MainWindow()
            window.settings.auto_check_updates = False
            window.ensurePolished()
            app.processEvents()
            assert window.cards_splitter.count() == 2 and window.workflow_frame.isAncestorOf(window.action_card)
            assert len(window.folder_card.rows) == 3
            assert not window.grab().isNull(), "Main window could not render"
            primary_fill = window.start_button.palette().color(QPalette.ColorGroup.Active, QPalette.ColorRole.Button)
            assert primary_fill.name().lower() == color("background-interactive").lower(), "UU DS not active at startup"
            assert window.start_button.isVisibleTo(window) and window.download_export_tabs_button.isVisibleTo(window)
            window.unity_locale_button.click()
            assert window.settings_button.isEnabled()
            window.direct_transfer_button.click()
            transfer = window.workspace.pages[-1]
            for index in (0, 1):
                transfer.direction_combo.setCurrentIndex(index)
                assert not transfer.apply_button.isEnabled() and not window.workflow_frame.grab().isNull()
            window.files_launcher.click()
            before, after = Path(directory) / "old.csv", Path(directory) / "new.csv"
            before.write_text("key,en\na,Old\n", encoding="utf-8")
            after.write_text("key,en\na,New\nb,Added\n", encoding="utf-8")
            comparison = compare_csv_files(before, after)
            model = ComparisonModel()
            model.filter(comparison, "differences", "")
            assert comparison.count("added") == 1 and model.rowCount() == 2
            locale = Path(directory) / "locale_en.asset"
            locale.write_text(
                "%YAML 1.1\n%TAG !u! tag:unity3d.com,2011:\n"
                "--- !u!114 &11400000\nMonoBehaviour:\n  mSource:\n"
                "    mTerms:\n    - Term: greeting\n      TermType: 0\n"
                "      Description: Test\n      Languages:\n      - Hello\n"
                "      Flags: 00\n      Languages_Touch: []\n"
                "    mLanguages:\n    - Name: English\n      Code: en\n      Flags: 0\n",
                encoding="utf-8",
            )
            exports = prepare_export([locale], Path(directory))
            backup_root = Path(directory) / "backups"
            apply_plan(exports, backup_root)
            translated = Path(directory) / "export_en.csv"
            translated.write_bytes(exports.changes[0].path.read_bytes())
            imports = prepare_import_pairs([translated], [locale], match_languages=True)
            apply_plan(imports, backup_root)
            assert read_asset(locale).terms[0]["Languages"] == ["Hello"]
            window.settings.unity_import_csv_files = [str(translated)]
            unity_dialog = UnityLocaleDialog(window.settings, parent=window)
            unity_dialog.set_assets([locale])
            assert unity_dialog.source_list.paths() == [translated]
            assert unity_dialog.target_list.paths() == [locale]
            unity_dialog.ensurePolished()
            assert not unity_dialog.grab().isNull(), "Unity Locale could not render"
            unity_dialog.plan = prepare_import_pairs([translated], [locale], match_languages=True)
            unity_dialog.apply()
            deadline = time.monotonic() + 10
            while unity_dialog.worker and time.monotonic() < deadline:
                app.processEvents()
                time.sleep(0.001)
            assert unity_dialog.worker is None, "Replace operation timed out"
            popup = unity_dialog.loading_dialog
            assert popup.isVisible() and not popup.busy and popup.backup_path
            assert popup.progress.value() == popup.progress.maximum()
            assert not popup.grab().isNull(), "Replace progress popup could not render"
            popup.accept()
            unity_dialog.close()
            loaded = read_asset(locale)
            start, end = loaded.spans["mTerms"]
            section = loaded.text[start:end]
            record = section[section.index("    - "):].replace("Flags: 00", "Flags: 01")
            locale.write_bytes((loaded.text[:end] + record + loaded.text[end:]).encode("utf-8"))
            duplicate_dialog = LocaleDuplicateDialog([locale], window)
            def wait_duplicate():
                deadline = time.monotonic() + 10
                while duplicate_dialog.worker and time.monotonic() < deadline:
                    app.processEvents()
                    time.sleep(0.001)
                assert duplicate_dialog.worker is None, "Duplicate worker timed out"
            duplicate_dialog.scan()
            wait_duplicate()
            assert duplicate_dialog.groups.rowCount() == 1 and duplicate_dialog.apply_button.isEnabled(), duplicate_dialog.status.text()
            assert not duplicate_dialog.grab().isNull(), "Duplicate dialog could not render"
            duplicate_dialog.cleanup()
            wait_duplicate()
            assert duplicate_dialog.wrote_files and not scan_duplicates([locale]).groups
            duplicate_dialog.close()
            # Verify the bundled schema and offline mapping UI on synthetic data.
            from import_localize.app.paths import ASSETS_DIR
            from import_localize.ui.mapping_dialog import MappingDialog
            schema = json.loads((ASSETS_DIR / "mapping.schema.json").read_text(encoding="utf-8"))
            mapping = Path(directory) / "mapping.json"
            mapping.write_text(json.dumps({
                "schema_version": "2.0.0", "project": "DG", "locales": ["en", "vi", "pt-BR"],
                "provenance_file": "unused.json",
                "matching": {k: v["const"] for k, v in schema["properties"]["matching"]["properties"].items()},
                "derivation_rules": [], "key_overrides": [], "abbreviations": [],
                "entries": [{"id": "dg.damage.1234567890", "groups": ["combat"],
                    "translations": {"en": "DMG", "vi": "ST", "pt-BR": "DNO"},
                    "aliases": {"en": [], "vi": [], "pt-BR": []},
                    "keys": ["cf_damage_title"], "context_required": False, "variants": [], "rejected": []}],
            }), encoding="utf-8")
            english = locale.read_text(encoding="utf-8").replace("greeting", "cf_damage_title").replace("Hello", "DMG")
            locale.write_text(english, encoding="utf-8")
            vi = locale.with_name("locale_vi.asset")
            vi.write_text(english.replace("English", "Vietnamese").replace("Code: en", "Code: vi")
                          .replace("DMG", "Wrong"), encoding="utf-8")
            window.settings.mapping_path = str(mapping)
            window.settings.unity_folder = directory
            mapping_dialog = MappingDialog(window.settings, [locale, vi], window, unity_assets=True)
            mapping_dialog.scan()
            deadline = time.monotonic() + 10
            while mapping_dialog.worker and time.monotonic() < deadline:
                app.processEvents()
                time.sleep(.001)
            assert mapping_dialog.worker is None, "Mapping audit timed out"
            assert mapping_dialog.report and mapping_dialog.report.wrong_keys == {"cf_damage_title"}, mapping_dialog.status.text()
            assert not mapping_dialog.mark_button.isEnabled()
            mapping_dialog.issues_table.selectRow(0)
            assert mapping_dialog.mark_button.isEnabled()
            assert mapping_dialog.issues_table.rowCount() == 1
            assert mapping_dialog.issues_table.columnCount() == 7
            assert "DMG" in mapping_dialog.issues_table.item(0, 4).text()
            assert "Wrong" in mapping_dialog.issues_table.item(0, 5).text()
            assert not mapping_dialog.grab().isNull(), "Mapping results could not render"
            mapping_dialog.toggle_focus_mode()
            app.processEvents()
            assert mapping_dialog.isFullScreen() and mapping_dialog.setup_panel.isHidden()
            assert mapping_dialog.mark_button.isVisible() and mapping_dialog.mark_button.isEnabled()
            assert not mapping_dialog.grab().isNull(), "Focused mapping table could not render"
            mapping_dialog.reject()  # Escape restores the normal layout.
            app.processEvents()
            assert not mapping_dialog.focus_mode and not mapping_dialog.files_table.isHidden()
            mapping_dialog.mark()
            assert mapping_dialog.annotations.has("vi", "cf_damage_title", "Wrong mapping")
            mapping_dialog.close()
            # Verify the packaged model without any network access, not just
            # an import of the Python wrapper around the native extension.
            from unittest.mock import patch
            from import_localize.ui.csv_language_dialog import CsvLanguageDialog
            language_csv = Path(directory) / "language.csv"
            language_csv.write_text("Key,Vietnamese\nwrong,Increase damage against enemies\n"
                                    "right,Tăng sát thương lên kẻ địch\n", encoding="utf-8")
            with patch("socket.socket.connect", side_effect=AssertionError("Language audit must be offline")):
                language_dialog = CsvLanguageDialog([language_csv], window)
                deadline = time.monotonic() + 45
                while language_dialog.worker and time.monotonic() < deadline:
                    app.processEvents()
                    time.sleep(.001)
                assert language_dialog.worker is None, "Language audit timed out"
                assert language_dialog.report and not language_dialog.report.errors, language_dialog.error_label.text()
                assert language_dialog.report.columns[0].counts["mismatch"] == 1
                assert language_dialog.report.columns[0].counts["match"] == 1
                assert not language_dialog.grab().isNull(), "Language results could not render"
                language_dialog.close()
            report = {
                "status": "ok", "qt_version": qVersion(),
                "platform": app.platformName(), "main_window_rendered": True,
                "uu_theme": True,
                "csv_comparison": True,
                "unity_locale": True,
                "locale_duplicates": True,
                "replace_progress": True,
                "offline_language_detection": True,
                "tls_context": True,
                "mapping_audit": True,
                "direct_workspace": True,
                "desc_annotations": True,
            }
            window.close()
            app.processEvents()
    except Exception:
        report["error"] = traceback.format_exc()
    Path(report_path).write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")
    return 0 if report["status"] == "ok" else 1
