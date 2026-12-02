import pytest

from import_localize.services.unity_desc_cleanup import prepare_desc_cleanup
from import_localize.services.unity_locale_service import UnityLocaleError, apply_plan, read_asset
from test_unity_locale import ASSET


@pytest.mark.parametrize("marks_only", [True, False])
def test_cleanup_preserves_other_fields_and_backs_up(tmp_path, marks_only):
    path = tmp_path / "locale_en.asset"
    text = ASSET.replace("old description", "|-\n        Lưu ý 🎲\n        Wrong mapping\n        Wrong languague\n        Text length")
    text = text.replace("Term: obsolete", "Term: 001").replace("Description:\n", "Description: new\n")
    original = ("\ufeff" + text.replace("\n", "\r\n")).encode()
    path.write_bytes(original)
    plan, rows = prepare_desc_cleanup([path], tmp_path, marks_only=marks_only)
    assert path.read_bytes() == original and len(rows) == (1 if marks_only else 2)
    backup = apply_plan(plan, tmp_path / "backups")
    assert next(backup.glob("*.bak")).read_bytes() == original
    assert path.read_bytes().startswith(b"\xef\xbb\xbf") and b"- yes\r\n" in path.read_bytes()
    assert [t["Description"] for t in read_asset(path).terms] == (["Lưu ý 🎲", "new"] if marks_only else ["", ""])
    assert not prepare_desc_cleanup([path], tmp_path, marks_only=marks_only)[0].changes


def test_cleanup_blocks_stale_preview(tmp_path):
    path = tmp_path / "locale_en.asset"
    path.write_text(ASSET)
    plan, _ = prepare_desc_cleanup([path], tmp_path, marks_only=False)
    path.write_text(ASSET.replace("old description", "edited"))
    with pytest.raises(UnityLocaleError, match="đã thay đổi"):
        apply_plan(plan, tmp_path / "backups")


def test_dialog_replaces_preview_when_mode_changes(app, tmp_path, monkeypatch):
    from import_localize.ui import unity_desc_dialog
    from test_unity_locale_ui import drain

    monkeypatch.setattr(unity_desc_dialog, "USER_CONFIG_DIR", tmp_path / "config")
    path = tmp_path / "locale_en.asset"
    path.write_text(ASSET)
    dialog = unity_desc_dialog.UnityDescDialog([path], tmp_path)
    dialog.show()
    dialog.preview()
    drain(app, dialog)
    assert not dialog.apply_button.isEnabled()
    dialog.mode.setCurrentIndex(1)
    drain(app, dialog)
    assert dialog.model.rows == [(path.name, "001", "old description", "")]
    assert dialog.apply_button.isEnabled() and path.read_text() == ASSET
    dialog.apply_button.click()
    drain(app, dialog)
    assert dialog.wrote_files and dialog.backup_button.isVisible()
    assert not read_asset(path).terms[0]["Description"]
    dialog.close()
