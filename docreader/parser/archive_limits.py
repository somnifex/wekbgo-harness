"""Bound Office and other archive inputs before selecting any parser."""
import io
import struct
import zipfile
import zlib
from pathlib import Path

MAX_DIRECTORY = 4 << 20
MAX_ENTRIES = 8192
MAX_ENTRY = 64 << 20
MAX_TOTAL = 256 << 20
_BLOCK = 64 << 10


class ArchiveError(ValueError):
    pass


def _check_directory(data: bytes) -> int:
    pos = data.rfind(b"PK\x05\x06", max(0, len(data) - 65557))
    if pos < 0 or pos + 22 > len(data):
        raise ArchiveError("Missing ZIP directory")
    disk, start, local, count, size, offset, comment = struct.unpack_from("<4H2IH", data, pos + 4)
    if disk or start or local != count:
        raise ArchiveError("Multi-disk ZIP is unsupported")
    if count == 65535 or max(size, offset) == 0xFFFFFFFF or data[pos-20:pos-16] == b"PK\x06\x07":
        raise ArchiveError("ZIP64 directory is unsupported")
    if size > MAX_DIRECTORY or count > MAX_ENTRIES:
        raise ArchiveError("ZIP directory exceeds limit")
    if offset + size != pos or pos + 22 + comment != len(data):
        raise ArchiveError("Invalid ZIP directory size")
    # Count the actual records before allocating ZipInfo instances.
    for _ in range(count):
        if data[offset:offset+4] != b"PK\x01\x02" or offset + 46 > pos:
            raise ArchiveError("Invalid ZIP directory entry")
        name, extra, note, disk = struct.unpack_from("<4H", data, offset + 28)
        if disk:
            raise ArchiveError("Multi-disk ZIP is unsupported")
        offset += 46 + name + extra + note
    if offset != pos:
        raise ArchiveError("Inconsistent ZIP directory count")
    return count


def _check_entry(data: bytes, info: zipfile.ZipInfo, limit: int) -> int:
    if info.file_size > limit:
        raise ArchiveError("ZIP content exceeds limit")
    if info.compress_type not in (zipfile.ZIP_STORED, zipfile.ZIP_DEFLATED) or info.flag_bits & 1:
        raise ArchiveError("Unsupported ZIP compression or encryption")
    offset = info.header_offset
    if data[offset:offset+4] != b"PK\x03\x04" or offset + 30 > len(data):
        raise ArchiveError("Invalid ZIP local header")
    flags, method = struct.unpack_from("<HH", data, offset + 6)
    crc, compressed, size, name, extra = struct.unpack_from("<3I2H", data, offset + 14)
    if method != info.compress_type or flags != info.flag_bits:
        raise ArchiveError("Inconsistent ZIP local header")
    if not flags & 8 and (crc != info.CRC or compressed not in (info.compress_size, 0xFFFFFFFF)
                          or size not in (info.file_size, 0xFFFFFFFF)):
        raise ArchiveError("Inconsistent ZIP local size")
    offset += 30 + name + extra
    end = offset + info.compress_size
    if end > len(data):
        raise ArchiveError("Truncated ZIP entry")
    # ZipExtFile truncates reads at the declared size. Check the raw stream too.
    inflater = zlib.decompressobj(-15) if method == zipfile.ZIP_DEFLATED else None
    total = checksum = 0
    while offset < end:
        chunk = data[offset:min(offset + _BLOCK, end)]
        offset += len(chunk)
        while chunk:
            block = inflater.decompress(chunk, _BLOCK) if inflater else chunk
            total += len(block)
            if total > info.file_size or (inflater and inflater.unused_data):
                raise ArchiveError("Inconsistent ZIP payload length")
            checksum = zlib.crc32(block, checksum)
            chunk = inflater.unconsumed_tail if inflater else b""
    if total != info.file_size or checksum != info.CRC or (inflater and not inflater.eof):
        raise ArchiveError("Invalid ZIP entry size or checksum")
    return total


def validate_archive(data: bytes, *, required: bool = False) -> None:
    if not data.startswith((b"PK\x03\x04", b"PK\x05\x06", b"PK\x07\x08", b"PK\x06\x06")):
        if required:
            raise ArchiveError("Expected an Office ZIP document")
        return
    count = _check_directory(data)
    remaining = MAX_TOTAL
    try:
        with zipfile.ZipFile(io.BytesIO(data)) as archive:
            if len(archive.infolist()) != count:
                raise ArchiveError("Inconsistent ZIP entry count")
            for info in archive.infolist():
                remaining -= _check_entry(data, info, min(MAX_ENTRY, remaining))
    except (zipfile.BadZipFile, zlib.error, struct.error) as exc:
        raise ArchiveError("Invalid ZIP document") from exc


def read_office_output(path: Path) -> bytes:
    with path.open("rb") as source:
        data = source.read(MAX_TOTAL + 1)
    if len(data) > MAX_TOTAL:
        raise ArchiveError("Converted document exceeds limit")
    validate_archive(data, required=True)
    return data
