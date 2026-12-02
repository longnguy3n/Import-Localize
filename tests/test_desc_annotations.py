from import_localize.services.desc_annotations import DescAnnotations, WRONG_MAPPING, WRONG_LANGUAGE, locales_for_table


def test_marked_desc_is_locale_specific_additive_and_idempotent():
    rows = [["Key", "Desc", "Vietnamese"], ["k", "new", "Xin chào"], ["K", "priority", "Một"]]
    notes = DescAnnotations()
    for reason in (WRONG_MAPPING, WRONG_LANGUAGE):
        notes.set_mark("vi", "k", reason)
    assert notes.apply_rows(rows, ["en"]) is rows
    result = notes.apply_rows(rows, ["vi"])
    assert result[1] == ["k", "new\nWrong mapping\nWrong languague", "Xin chào"]
    assert result[2] == rows[2] and rows[1][1] == "new"
    assert notes.apply_rows(result, ["vi"]) is result
    saved = notes.snapshot()
    notes.clear()
    assert saved.apply_rows(rows, ["vi"]) == result


def test_missing_desc_only_inserted_when_needed_in_i2_column_order():
    rows = [["Key", "Type", "Portuguese [pt-BR]"], ["k", "Text", "Olá"], ["other", "Text", "Sim"]]
    notes = DescAnnotations()
    notes.set_mark("pt-BR", "k", WRONG_MAPPING)
    assert locales_for_table(rows[0], "upload_pt-BR") == ("pt-br",)
    assert notes.apply_rows(rows, ["pt-PT"]) is rows
    output = notes.apply_rows(rows, ["pt_br"])
    assert output == [["Key", "Type", "Desc", "Portuguese [pt-BR]"], ["k", "Text", "Wrong mapping", "Olá"], ["other", "Text", "", "Sim"]]


def test_upload_rechecks_chinese_mapping_markers_separately(tmp_path):
    import json
    from pathlib import Path
    from import_localize.models.import_job import CsvBundle, ImportJob
    from import_localize.services.desc_annotations import clean_upload_mapping
    from test_unity_locale import ASSET

    data = json.loads((Path(__file__).parent / "fixtures/mapping_v2.json").read_text(encoding="utf-8"))
    data["locales"].extend(["zh-CN", "zh-TW"])
    data["entries"][0]["translations"].update({"zh-CN": "伤害", "zh-TW": "傷害"})
    mapping = tmp_path / "mapping.json"
    mapping.write_text(json.dumps(data), encoding="utf-8")
    plans = []
    for code, label, value in (("en", "English", "DMG"), ("zh-CN", "Chinese (Simplified)", "伤害"),
                               ("zh-TW", "Chinese (Traditional)", "伤害"), ("ko", "Korean", "미확인")):
        bundle = CsvBundle(header=["Key", "Desc", label], rows=[["skill", WRONG_MAPPING, value]])
        plans.append((bundle, ImportJob((), "", sheet_name="upload_" + code)))
        (tmp_path / f"locale_{code}.asset").write_text(ASSET.replace("Name: English", f"Name: {label}")
            .replace("Code: en", f"Code: {code}").replace("Term: 001", "Term: skill")
            .replace("- yes", "- " + value), encoding="utf-8")
    # A stale CSV has the canonical Taiwanese spelling, but Unity does not.
    plans[2][0].rows[0][-1] = "傷害"
    clean_upload_mapping(plans, mapping, None, tmp_path)
    assert [bundle.rows[0][1] for bundle, _ in plans] == ["", "", WRONG_MAPPING, WRONG_MAPPING]
