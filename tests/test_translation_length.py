import json

import pytest

from import_localize.config.settings import AppSettings, SettingsRepository
from import_localize.services.desc_annotations import TEXT_LENGTH
from import_localize.services.translation_length import audit_lengths, visible_length
from import_localize.ui import main_window
from import_localize.ui.translation_length_dialog import TranslationLengthDialog
from test_unity_locale import ASSET
from test_unity_locale_ui import drain


def write_asset(folder, code, terms):
    block = ASSET[ASSET.index("    - Term: 001"):ASSET.index("    - Term: obsolete")]
    text = ASSET[:ASSET.index("    - Term: 001")] + "".join(
        block.replace("Term: 001", "Term: " + key).replace("- yes", "- " + json.dumps(value, ensure_ascii=False))
        for key, value in terms) + ASSET[ASSET.index("    CaseInsensitiveTerms:"):]
    (folder / f"locale_{code}.asset").write_text(text.replace("Code: en", "Code: " + code)
            .replace("Name: English", "Name: " + code), encoding="utf-8")


def test_count_rendered_graphemes_and_protected_tokens():
    assert visible_length("<color=#fff><b>e\u0301</b></color>👩‍💻{0:00%}") == 3
    assert visible_length("中<br>文") == visible_length("中\\n文") == 3
    assert visible_length("< 5") == 3
    assert visible_length("<b></b>") == 0


def test_source_missing_or_ambiguous_and_sparse_keys(tmp_path):
    def scan():
        return audit_lengths(tmp_path, lambda *_: None, lambda: False)
    write_asset(tmp_path, "vi", [("a", "ngắn")])
    with pytest.raises(ValueError, match="locale_en"):
        scan()
    write_asset(tmp_path, "en-US", [("a", "1234"), ("dup", "A"), ("dup", "B"), ("missing", "hi")])
    assert {r.key: r.level(130) for r in scan()} == {"a": "green", "dup": "unknown", "missing": "unknown"}
    write_asset(tmp_path, "en-GB", [("a", "1234")])
    with pytest.raises(ValueError, match="duy nhất"):
        scan()


def test_check_length_from_menu_to_desc(app, tmp_path, monkeypatch):
    repo = SettingsRepository(tmp_path / "settings.json")
    repo.save(AppSettings(auto_check_updates=False, unity_folder=str(tmp_path)))
    monkeypatch.setattr(main_window, "SettingsRepository", lambda: repo)
    keys = ("equal", "short", "medium", "edge", "long", "empty")
    write_asset(tmp_path, "en", [(key, "abcdefghij") for key in keys])
    write_asset(tmp_path, "pl", [(key, "x" * n) for key, n in zip(keys, (10, 4, 11, 13, 14, 0))])
    window = main_window.MainWindow()
    try:
        window.length_action.trigger()
        dialog = window.findChild(TranslationLengthDialog)
        drain(app, dialog)
        assert {r.key: r.level(130) for r in dialog.model.rows} == dict(zip(keys, (
            "green", "green", "yellow", "yellow", "red", "unknown")))
        dialog.limit.setValue(140)
        dialog.level.setCurrentIndex(dialog.level.findData("red"))
        assert dialog.model.rowCount() == 0
        dialog.limit.setValue(130)
        assert dialog.model.rowCount() == 1
        dialog.select_button.click()
        dialog.mark_button.click()
        marks = window.desc_annotations
        rows = [["Key", "Desc", "pl"], ["long", "", "x" * 14]]
        assert marks.apply_rows(rows, ["pl"])[1][1] == TEXT_LENGTH
        assert marks.apply_rows(rows, ["de"]) is rows
        write_asset(tmp_path, "pl", [("long", "x")])
        dialog.scan_button.click()
        drain(app, dialog)
        assert not marks.has("pl", "long", TEXT_LENGTH)
        dialog.reject()
    finally:
        window.close()
