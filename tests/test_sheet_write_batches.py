import json
from concurrent.futures import CancelledError
from types import SimpleNamespace

import pytest
from requests.exceptions import ReadTimeout

from import_localize.models.import_job import CsvBundle, ImportJob
from import_localize.services import google_service as sheets
from import_localize.services.sheet_write_batch import WriteReceipt, raw_values_match, value_blocks, write_batches


def test_actual_utf8_bytes_and_oversize_rows_are_split_without_losing_cells():
    from gspread.utils import a1_to_rowcol
    values = [["Đá🔥" * 5 + '"\\' for _ in range(7)] for _ in range(11)]
    reconstructed = {}
    batches = list(write_batches("RAW", value_blocks("a'b", values), 220))
    assert len(batches) > 1
    for blocks, body in batches:
        assert len(body) <= 220 and "Đá🔥".encode() in body
        for block, entry in zip(blocks, json.loads(body)["data"], strict=True):
            assert entry["range"] == block.address and block.address.startswith("'a''b'!")
            first = block.address.split("!")[1].split(":")[0]
            r, c = a1_to_rowcol(first)
            for i, row in enumerate(entry["values"], r):
                for j, value in enumerate(row, c):
                    assert (i, j) not in reconstructed
                    reconstructed[i, j] = value
    assert reconstructed == {(i, j): val for i, row in enumerate(values, 1) for j, val in enumerate(row, 1)}


def test_raw_verification_distinguishes_types_and_ragged_trailing_blanks():
    block, = value_blocks("vi", [["001", "=1+1", "", ""], ["x"]])
    def cell(kind, value):
        return {"userEnteredValue": {kind: value}}
    first = [cell("stringValue", "001"), cell("stringValue", "=1+1")]
    rows = [{"values": first}, {"values": [cell("stringValue", "x")]}]
    result = [{"properties": {"title": "vi"}, "data": [{"rowData": rows}]}]
    assert raw_values_match([block], result)
    first[1] = cell("formulaValue", "=1+1")
    assert not raw_values_match([block], result)
    first[1] = cell("stringValue", "=1+1")
    rows[1]["values"].append(cell("stringValue", "obsolete"))
    assert not raw_values_match([block], result)
    assert not raw_values_match([block], [])


@pytest.mark.parametrize("outcome", ["confirmed", "different", "failure", "stop", "USER_ENTERED"])
def test_upload_uses_long_timeout_verifies_before_retry_and_clears_only_after_success(monkeypatch, outcome):
    from test_google_retry import _Response
    calls = []
    cancelled = False
    grid = {"properties": {"title": "upload_vi"}, "data": [{"rowData": [
        {"values": [{"userEnteredValue": {"stringValue": "Key"}}]},
        {"values": [{"userEnteredValue": {"stringValue": "001"}}]},
    ]}]}

    def request(method, url, timeout, **kwargs):
        nonlocal cancelled
        assert method == "POST" and timeout[1] > 180
        if url.endswith("values:batchClear"):
            assert kwargs["json"]["ranges"] == ["'upload_vi'!3:100"]
            calls.append("clear")
            return _Response()
        assert url.endswith("values:batchUpdate")
        calls.append("write")
        payload = json.loads(kwargs["data"])
        assert payload["data"][0]["range"] == "'upload_vi'!A1:A2"
        if outcome == "failure":
            return _Response(403)
        if outcome == "stop":
            cancelled = True
        if calls.count("write") == 1:
            raise ReadTimeout("response lost")
        return _Response()

    def read_back(credentials, method, url, **kwargs):
        calls.append("verify")
        assert url.endswith(":getByDataFilter")
        assert kwargs["json"]["dataFilters"] == [{"a1Range": "'upload_vi'!A1:A2"}]
        return _Response(200, {"sheets": [grid] if outcome == "confirmed" else []})

    connection = SimpleNamespace(spreadsheet_id="id", credentials=object(), worksheet_cache={},
                                 authorized_session=SimpleNamespace(request=request))
    monkeypatch.setattr(sheets, "_request_in_background", read_back)
    monkeypatch.setattr(sheets, "_sleep_with_cancel", lambda *_: None)
    monkeypatch.setattr(sheets, "_apply_structure_requests_resilient", lambda *a, **kw: ["'upload_vi'!3:100"])
    job = ImportJob((), "", sheet_name="upload_vi", value_input_option="USER_ENTERED" if outcome == "USER_ENTERED" else "RAW")
    def upload():
        return sheets.upload_bundles_fast(connection, [(CsvBundle(["Key"], [["001"]]), job)],
                                          cancel_callback=lambda: cancelled)
    if outcome in ("failure", "stop"):
        with pytest.raises(CancelledError if outcome == "stop" else sheets.SheetPermissionError):
            upload()
        assert calls == ["write"]
    else:
        assert upload() == 1
        expected = {"confirmed": ["write", "verify", "clear"], "different": ["write", "verify", "write", "clear"],
                    "USER_ENTERED": ["write", "write", "clear"]}
        assert calls == expected[outcome]


def test_retry_skips_confirmed_raw_packet_and_resumes_after_failure(monkeypatch):
    from test_google_retry import _Response
    events = []
    fail_second = True
    def send(method, url, **kwargs):
        if url.endswith("batchClear"):
            events.append("clear")
            return _Response()
        data = json.loads(kwargs["data"])["data"]
        title = data[0]["range"].split("!")[0]
        events.append(title)
        return _Response(403 if title == "'two'" and fail_second else 200)

    monkeypatch.setattr(sheets, "UPLOAD_MAX_REQUEST_BYTES", 170)
    monkeypatch.setattr(sheets, "_apply_structure_requests_resilient", lambda *a, **kw: ["'two'!5:10"])
    matching = {"one": True, "two": False}
    monkeypatch.setattr(sheets, "_confirm_raw_write", lambda c, base, blocks, *args: matching[blocks[0].title])
    receipt = WriteReceipt()
    conn = SimpleNamespace(spreadsheet_id="book", worksheet_cache={}, authorized_session=SimpleNamespace(request=send))
    uploads = [(CsvBundle(["Key"], [["v" * 48]]), ImportJob((), "", sheet_name=tab)) for tab in ("one", "two")]
    with pytest.raises(sheets.SheetPermissionError):
        sheets.upload_bundles_fast(conn, uploads, receipt=receipt)
    assert events == ["'one'", "'two'"]
    fail_second = False
    assert sheets.upload_bundles_fast(conn, uploads, receipt=receipt) == 2
    assert events == ["'one'", "'two'", "'two'", "clear"]
    matching["one"] = False
    with pytest.raises(sheets.StalePreviewError):
        sheets.upload_bundles_fast(conn, uploads, receipt=receipt)
