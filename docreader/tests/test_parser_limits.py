import io
import os
import tempfile
import unittest
import zipfile
from dataclasses import replace
from pathlib import Path
from unittest.mock import patch

from PIL import Image

from docreader import auth, config, init_token
from docreader.parser import archive_limits as archive, opendataloader_parser as odl
from docreader.parser.office_process import SandboxExecutor, convert_office
from docreader.parser.parser import Parser


class ParserLimitsTest(unittest.TestCase):
    def test_archive_rejected_before_dispatch(self):
        buf = io.BytesIO()
        with zipfile.ZipFile(buf, "w", zipfile.ZIP_DEFLATED) as z:
            z.writestr("data", b"test")
            z.writestr("empty", b"")
        data = buf.getvalue()
        archive.validate_archive(b"plain text")
        with patch.object(archive, "MAX_ENTRY", 4), patch.object(archive, "MAX_TOTAL", 4):
            archive.validate_archive(data)
        parser = Parser()
        with patch.object(archive, "MAX_ENTRY", 3), patch.object(parser.registry, "get_parser_class") as dispatch:
            for parse in (parser.parse_file, parser.parse_file_stream):
                with self.assertRaises(archive.ArchiveError):
                    parse("test.docx", "docx", data)
            dispatch.assert_not_called()
        for field, value, error in [(4, 1, "Multi-disk"), (12, 0xffffffff, "ZIP64"), (12, 0, "directory size")]:
            with self.subTest(error=error), patch.object(parser.registry, "get_parser_class") as dispatch:
                record = bytearray(data)
                width = 2 if field == 4 else 4
                pos = len(data) - 22 + field
                record[pos:pos + width] = value.to_bytes(width, "little")
                for parse in (parser.parse_file, parser.parse_file_stream):
                    with self.assertRaisesRegex(archive.ArchiveError, error):
                        parse("test.docx", "docx", bytes(record))
                dispatch.assert_not_called()

    @patch("docreader.parser.office_process.find_soffice", return_value="soffice")
    def test_office_conversion_checks_output_before_return(self, _binary):
        buf = io.BytesIO()
        with zipfile.ZipFile(buf, "w", zipfile.ZIP_DEFLATED) as z:
            z.writestr("data", b"test")
        data = buf.getvalue()

        def convert(command):
            target = command[command.index("--convert-to") + 1]
            Path(command[-1]).with_suffix("." + target).write_bytes(output)
            return b"", b"", 0

        with patch.object(SandboxExecutor, "execute_in_sandbox", side_effect=convert), \
                patch.object(archive, "MAX_TOTAL", len(data)):
            for source, target in [(".doc", "docx"), (".xls", "xlsx"), (".ppt", "pptx")]:
                with self.subTest(target=target):
                    output = data
                    self.assertEqual(convert_office(b"input", source, target), data)
                    with patch.object(archive, "MAX_ENTRY", 3), self.assertRaisesRegex(archive.ArchiveError, "content"):
                        convert_office(b"input", source, target)
                    output = data + b"x"
                    with self.assertRaisesRegex(archive.ArchiveError, "Converted document"):
                        convert_office(b"input", source, target)

    def test_odl_stream_budget_and_cleanup(self):
        temp = []

        def convert(pdf, output, images, overrides):
            temp.append(Path(output))
            for name, size, color in [("logo", (70, 70), "red"), ("copy", (70, 70), "red"),
                                      ("small", (63, 63), "blue"), ("tall", (63, 64), "blue")]:
                Image.new("RGB", size, color).save(Path(images, name + ".png"))
            Path(output, "doc.md").write_text('![a](logo.png) ![b](small.png) <img src="tall.png">' +
                                             ' ![c](images/copy.png)' * 9)

        parser = odl.OpenDataLoaderParser(file_name="doc.pdf", file_type="pdf")
        with patch.object(odl, "CONFIG", replace(config.CONFIG, odl_max_images=1)), \
                patch.object(odl, "_run_convert", convert), \
                patch.object(odl, "opendataloader_available", return_value=(True, "")):
            stream = parser.parse_stream(b"pdf")
            self.assertTrue(temp[-1].exists())
            self.assertEqual(stream.image_count, 1)
            self.assertIn('src="images/tall.png"', stream.document.content)
            self.assertNotIn("copy.png", stream.document.content)
            stream.close()
            self.assertFalse(temp[-1].exists())
            doc = parser.parse_into_text(b"pdf")
            self.assertEqual(doc.content, stream.document.content)
            self.assertEqual(list(doc.images), ["images/tall.png"])
            self.assertFalse(temp[-1].exists())

    def test_auth_and_token_reuse(self):
        with tempfile.TemporaryDirectory() as tmp, patch.dict(os.environ, {}, clear=True):
            with self.assertRaises(auth.TLSConfigError):
                auth.AuthInterceptor()
            path = Path(tmp, "token")
            os.environ["DOCREADER_TOKEN_FILE"] = str(path)
            init_token.initialize(path)
            try:
                token = auth.server_token()
                init_token.initialize(path)
                self.assertEqual(auth.server_token(), token)
                os.environ["GRPC_AUTH_TOKEN"] = "explicit"
                self.assertEqual(auth.server_token(), "explicit")
            finally:
                path.chmod(0o600)
            path.write_bytes(b"")
            with self.assertRaises(ValueError):
                init_token.initialize(path)

    def test_config_defaults_and_display(self):
        with patch.dict(os.environ, {"EXTERNAL_HTTP_PROXY": "user:secret@host:8888",
                                     "DOCREADER_EXTERNAL_HTTPS_PROXY": "https://secret@host",
                                     "DOCREADER_ODL_MAX_IMAGES": "0",
                                     "DOCREADER_ODL_REPEAT_IMAGE_THRESHOLD": "0"}, clear=True):
            with patch.object(config, "CONFIG", config.load_config()):
                self.assertEqual(config.CONFIG.odl_max_images, 500)
                self.assertEqual(config.CONFIG.odl_repeat_image_threshold, 0)
                self.assertNotIn("secret", str(config.dump_config()))
                self.assertIn("secret", str(config.dump_config(False)))
                self.assertEqual(config._mask_proxy("http://user:secret@[broken"), "***")
