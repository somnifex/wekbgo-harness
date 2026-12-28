"""Emit inclusive, one-based PDF ranges and length-prefixed document bytes."""
import struct
import sys

import pymupdf

source = sys.stdin.buffer.read()
out = sys.stdout.buffer
size_limit = 10 << 20
written = 0


def emit(doc, start, stop):
    global written
    if start == 0 and stop == len(doc) and len(source) <= size_limit:
        data = source
    else:
        with pymupdf.open() as part:
            part.insert_pdf(doc, from_page=start, to_page=stop - 1)
            data = part.tobytes(garbage=3, deflate=True, no_new_id=True)
    if len(data) > size_limit:
        if stop - start == 1:
            raise ValueError('page too large')
        mid = (start + stop) // 2
        emit(doc, start, mid)
        emit(doc, mid, stop)
        return
    written += len(data)
    if written > 128 << 20:
        raise ValueError('output too large')
    out.write(struct.pack('>III', start + 1, stop, len(data)))
    out.write(data)


with pymupdf.open(stream=source, filetype='pdf') as pdf:
    if pdf.needs_pass or not 1 <= len(pdf) <= 2000:
        raise ValueError('invalid PDF')
    out.write(struct.pack('>I', len(pdf)))
    for first in range(0, len(pdf), 100):
        emit(pdf, first, min(first + 100, len(pdf)))
