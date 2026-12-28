"""LibreOffice helpers for normalizing legacy or unusual Excel uploads."""

from __future__ import annotations

import io
from .office_process import convert_office, find_soffice

_XLS_MAGIC = b"\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"
_ZIP_MAGIC = b"PK\x03\x04"


def detect_excel_format(content: bytes) -> str | None:
    """Return pandas/excel format id: xlsx, xls, xlsb, ods, or None."""
    if not content:
        return None

    from pandas.io.excel._base import inspect_excel_format

    # pandas 3 refuses raw bytes ("Expected file path name or file-like
    # object"), and setup.py only floors pandas at 2.x, so the workbook has to
    # travel as a file-like object the newer versions still accept.
    ext = inspect_excel_format(content_or_path=io.BytesIO(content))
    if ext in ("xlsx", "xls", "xlsb", "ods"):
        return ext
    return None


def engine_for_format(ext: str | None) -> str:
    if ext == "xls":
        return "xlrd"
    if ext in ("xlsx", "xlsb"):
        return "openpyxl"
    if ext == "ods":
        return "odf"
    return "openpyxl"


def convert_excel_to_xlsx_bytes(content: bytes, suffix: str = ".xlsx") -> bytes | None:
    detected = detect_excel_format(content)
    if detected not in ("xls", "ods", "xlsb"):
        return None
    source = ".et" if detected == "xls" and suffix == ".et" else "." + detected
    return convert_office(content, source, "xlsx")


def normalize_excel_bytes(content: bytes, file_type: str | None = None) -> bytes:
    detected = detect_excel_format(content)
    if detected in ("xls", "xlsx"):
        return content
    if detected in ("ods", "xlsb"):
        converted = convert_excel_to_xlsx_bytes(content, suffix="." + detected)
        if converted and detect_excel_format(converted) == "xlsx":
            return converted
    raise ValueError("Unrecognized Excel file format or conversion unavailable")
