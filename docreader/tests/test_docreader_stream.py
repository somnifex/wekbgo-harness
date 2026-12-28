import io
import os
import unittest
from dataclasses import replace
from types import SimpleNamespace
from unittest.mock import patch

from PIL import Image

import docreader.parser.opendataloader_parser as odl
import docreader.parser.pdf_parser as pdf_parser
from docreader.main import DocReaderServicer
from docreader.proto.docreader_pb2 import ReadConfig, ReadRequest


def _scanned_pdf(page_count=2):
    buffer = io.BytesIO()
    pages = [Image.new("RGB", (64, 64), color) for color in ("white", "black")]
    sequence = (pages * ((page_count // len(pages)) + 1))[:page_count]
    sequence[0].save(
        buffer,
        format="PDF",
        save_all=True,
        append_images=sequence[1:],
    )
    return buffer.getvalue()


class _NoopPreprocessRunner:
    def __init__(self):
        self.limits = SimpleNamespace(max_workers=1)

    def run(self, *args, **kwargs):
        return None

    def close(self):
        pass


class ReadStreamPDFTest(unittest.TestCase):
    def test_scanned_fallback_limits_rendered_pages_only(self):
        def empty_conversion(pdf_path, output_dir, image_dir, **kwargs):
            with open(os.path.join(output_dir, "scan.md"), "w", encoding="utf-8") as out:
                out.write("")

        content = _scanned_pdf(600)
        fallback = odl.OpenDataLoaderParser(file_name="scan.pdf", file_type="pdf")
        direct = pdf_parser.PDFScannedParser(file_name="scan.pdf", file_type="pdf")
        with (
            patch.object(odl, "opendataloader_available", return_value=(True, "")),
            patch.object(odl, "_run_convert", side_effect=empty_conversion),
            patch.object(odl, "CONFIG", replace(odl.CONFIG, odl_max_images=500, odl_max_content_chars=0)),
            patch.object(pdf_parser, "CONFIG", replace(pdf_parser.CONFIG, pdf_render_parallelism=1)),
        ):
            for parser, expected in [(fallback, 500), (direct, 600)]:
                with parser.parse_stream(content) as stream:
                    self.assertEqual(stream.document.metadata["page_count"], 600)
                    self.assertEqual(stream.image_count, expected)
                    self.assertEqual(sum(1 for _ in stream.images), expected)

    def test_metadata_precedes_lazy_scanned_page_rendering(self):
        config = ReadConfig()
        config.parser_engine_overrides["pdf_force_scanned"] = "true"
        request = ReadRequest(
            file_content=_scanned_pdf(2),
            file_name="scan.pdf",
            file_type="pdf",
            config=config,
        )
        service = DocReaderServicer(preprocess_runner=_NoopPreprocessRunner())
        real_render = pdf_parser._render_page_to_jpeg
        stream = None

        try:
            with patch.object(
                pdf_parser,
                "CONFIG",
                replace(pdf_parser.CONFIG, pdf_render_parallelism=1),
            ):
                with patch.object(
                    pdf_parser,
                    "_render_page_to_jpeg",
                    wraps=real_render,
                ) as render:
                    stream = service.ReadStream(request, None)
                    meta = next(stream).meta
                    self.assertEqual(meta.image_count, 2)
                    self.assertEqual(render.call_count, 0)

                    first = next(stream).image
                    self.assertEqual(first.filename, "scan_page_1.jpg")
                    self.assertTrue(first.image_data.startswith(b"\xff\xd8"))
                    self.assertEqual(render.call_count, 1)

                    second = next(stream).image
                    self.assertEqual(second.filename, "scan_page_2.jpg")
                    self.assertTrue(second.image_data.startswith(b"\xff\xd8"))
                    self.assertEqual(render.call_count, 2)

                    with self.assertRaises(StopIteration):
                        next(stream)
        finally:
            if stream is not None:
                stream.close()
            service.close()

    def test_cancelling_after_metadata_removes_temporary_pdf(self):
        config = ReadConfig()
        config.parser_engine_overrides["pdf_force_scanned"] = "true"
        request = ReadRequest(
            file_content=_scanned_pdf(2),
            file_name="scan.pdf",
            file_type="pdf",
            config=config,
        )
        service = DocReaderServicer(preprocess_runner=_NoopPreprocessRunner())
        real_write = pdf_parser._write_pdf_temp_file
        temp_paths = []
        stream = None

        def record_temp_path(content):
            path = real_write(content)
            temp_paths.append(path)
            return path

        try:
            with patch.object(
                pdf_parser,
                "CONFIG",
                replace(pdf_parser.CONFIG, pdf_render_parallelism=1),
            ):
                with patch.object(
                    pdf_parser,
                    "_write_pdf_temp_file",
                    side_effect=record_temp_path,
                ):
                    stream = service.ReadStream(request, None)
                    self.assertEqual(next(stream).meta.image_count, 2)
                    self.assertEqual(len(temp_paths), 1)
                    self.assertTrue(os.path.exists(temp_paths[0]))
                    stream.close()
                    self.assertFalse(os.path.exists(temp_paths[0]))
        finally:
            if stream is not None:
                stream.close()
            service.close()


if __name__ == "__main__":
    unittest.main()
