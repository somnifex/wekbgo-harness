"""Unit tests for OpenDataLoader parser helpers (no JVM required)."""

import base64
import os
import sys
import tempfile
import unittest
from dataclasses import replace
from pathlib import Path
from unittest import mock

from PIL import Image

import docreader.parser.opendataloader_parser as odl
from docreader.config import load_config
from docreader.parser.opendataloader_parser import (
    OpenDataLoaderParser,
    _collect_images_under_output,
    _find_markdown_file,
    _normalize_odl_image_url,
    _ping_hybrid,
    _run_convert,
    _rewrite_markdown_image_refs,
    opendataloader_available,
)


class OpenDataLoaderHelpersTest(unittest.TestCase):
    def test_hybrid_health_probe_blocks_private_url_before_request(self):
        with mock.patch(
            "docreader.parser.opendataloader_parser.is_ssrf_safe_url",
            return_value=(False, "restricted test address"),
        ), mock.patch("urllib.request.build_opener") as build_opener:
            ok, msg = _ping_hybrid("http://127.0.0.1:8080", retries=1)

        self.assertFalse(ok)
        self.assertIn("SSRF", msg)
        build_opener.assert_not_called()

    def test_convert_blocks_private_hybrid_url_at_final_sink(self):
        fake_module = mock.Mock()
        with mock.patch.dict(sys.modules, {"opendataloader_pdf": fake_module}):
            with self.assertRaisesRegex(RuntimeError, "SSRF"):
                _run_convert(
                    "/tmp/input.pdf",
                    "/tmp/output",
                    "/tmp/output/images",
                    overrides={
                        "odl_hybrid": "docling-fast",
                        "odl_hybrid_url": "http://169.254.169.254/latest/meta-data",
                    },
                )

        fake_module.convert.assert_not_called()

    def test_find_markdown_prefers_stem_match(self):
        with tempfile.TemporaryDirectory() as d:
            other = os.path.join(d, "other.md")
            target = os.path.join(d, "paper.md")
            with open(other, "w") as f:
                f.write("x")
            with open(target, "w") as f:
                f.write("# Title")
            self.assertEqual(_find_markdown_file(d, "paper"), target)

    def test_collect_and_rewrite_images(self):
        with tempfile.TemporaryDirectory() as d:
            img_dir = os.path.join(d, "images")
            os.makedirs(img_dir)
            png = os.path.join(img_dir, "fig1.png")
            with open(png, "wb") as f:
                f.write(b"\x89PNG\r\n\x1a\n")
            images = _collect_images_under_output(d)
            self.assertIn("images/fig1.png", images)
            md = "See ![fig](images/fig1.png) and ![alt](./fig1.png)."
            out = _rewrite_markdown_image_refs(md, images)
            self.assertIn("![fig](images/fig1.png)", out)
            self.assertIn("![alt](images/fig1.png)", out)

    def test_rewrite_odl_angle_bracket_and_entity_urls(self):
        images = {"images/imageFile1.png": "e30="}
        for md_in in (
            "![image 1](<images/imageFile1.png>)",
            "![image 1](&lt;images/imageFile1.png&gt;)",
        ):
            out = _rewrite_markdown_image_refs(md_in, images)
            self.assertEqual("![image 1](images/imageFile1.png)", out)

    def test_normalize_odl_image_url(self):
        self.assertEqual(
            _normalize_odl_image_url("&lt;images/imageFile2.png&gt;"),
            "images/imageFile2.png",
        )
        self.assertEqual(
            _normalize_odl_image_url("<images/imageFile2.png>"),
            "images/imageFile2.png",
        )

    def test_rewrite_skips_data_uris(self):
        md = "![x](data:image/png;base64,abc)"
        self.assertEqual(_rewrite_markdown_image_refs(md, {"images/a.png": "e30="}), md)


class OpenDataLoaderParserTest(unittest.TestCase):
    def test_zero_limits_and_binary_megabytes(self):
        keys = ("MAX_IMAGES", "MAX_IMAGE_MB", "MAX_TOTAL_IMAGE_MB", "REPEAT_IMAGE_THRESHOLD", "MAX_CONTENT_CHARS")
        with mock.patch.dict(os.environ, {"DOCREADER_ODL_" + key: "0" for key in keys}):
            config = load_config()
        self.assertEqual((config.odl_max_images, config.odl_max_image_mb, config.odl_max_total_image_mb), (500, 10, 100))
        self.assertEqual((config.odl_repeat_image_threshold, config.odl_max_content_chars), (0, 0))
        with tempfile.TemporaryDirectory() as tmp, mock.patch.object(odl, "CONFIG", replace(config, odl_max_image_mb=1)):
            image = Path(tmp, "image.png")
            Image.new("RGB", (64, 64)).save(image)
            data = image.read_bytes().ljust(1024 * 1024, b"\0")
            image.write_bytes(data)
            markdown = "![image](image.png)\n" * 12
            self.assertEqual(len(odl._select_images(markdown, tmp)[1]), 1)
            image.write_bytes(data + b"x")
            self.assertFalse(odl._select_images(markdown, tmp)[1])

    @mock.patch.object(odl, "opendataloader_available", return_value=(True, ""))
    def test_late_watermark_and_stream_cleanup(self, _available):
        def convert(pdf_path, output_dir, image_dir, **kwargs):
            for name, size, color in [("small", (63, 63), "red"), ("mark", (64, 64), "blue"),
                                      ("first", (63, 64), "green"), ("last", (64, 64), "white")]:
                Image.new("RGB", size, color).save(Path(image_dir, name + ".png"))
            for i in range(2000):
                Path(image_dir, f"unused{i}.png").hardlink_to(Path(image_dir, "first.png"))
            refs = ["small", "mark", "first", "last"] + ["mark"] * 9
            Path(output_dir, "doc.md").write_text("\n".join(f"![{n}](images/{n}.png)" for n in refs))

        parser = OpenDataLoaderParser(file_name="doc.pdf", file_type="pdf")
        config = replace(odl.CONFIG, odl_max_images=2, odl_repeat_image_threshold=10, odl_max_content_chars=0)
        with mock.patch.object(odl, "CONFIG", config), mock.patch.object(odl, "_run_convert", side_effect=convert) as call:
            with mock.patch.object(base64, "b64encode", wraps=base64.b64encode) as encode:
                document = parser.parse_into_text(b"pdf")
                self.assertEqual(encode.call_count, 2)
            self.assertEqual(list(document.images), ["images/first.png", "images/last.png"])
            with parser.parse_stream(b"pdf") as stream:
                self.assertEqual(stream.document.content, document.content)
                self.assertEqual(stream.image_count, 2)
                images = [(i.ref_path, base64.b64encode(i.image_data).decode()) for i in stream.images]
                self.assertEqual(images, list(document.images.items()))
            with parser.parse_stream(b"pdf") as stream:
                next(stream.images)
                folder = Path(call.call_args.args[1])
                self.assertTrue(folder.exists())
            self.assertFalse(folder.exists())

    @mock.patch("docreader.parser.opendataloader_parser.opendataloader_available")
    @mock.patch("docreader.parser.opendataloader_parser._run_convert")
    def test_parse_reads_markdown_and_images(self, mock_convert, mock_avail):
        mock_avail.return_value = (True, "")

        def fake_convert(pdf_path, output_dir, image_dir, overrides=None):
            stem = os.path.splitext(os.path.basename(pdf_path))[0]
            md_path = os.path.join(output_dir, f"{stem}.md")
            with open(md_path, "w") as f:
                f.write("# Hello\n\n![pic](images/pic.png)\n")
            os.makedirs(image_dir, exist_ok=True)
            Image.new("RGB", (64, 64)).save(os.path.join(image_dir, "pic.png"))

        mock_convert.side_effect = fake_convert

        parser = OpenDataLoaderParser(file_name="doc.pdf", file_type="pdf")
        doc = parser.parse_into_text(b"%PDF-1.4 fake")
        self.assertIn("# Hello", doc.content)
        self.assertIn("images/pic.png", doc.content)
        self.assertIn("images/pic.png", doc.images)
        self.assertEqual(doc.metadata.get("parser_engine"), "opendataloader")

    @mock.patch("docreader.parser.opendataloader_parser.shutil.which", return_value=None)
    def test_availability_requires_java(self, _which):
        with mock.patch(
            "docreader.parser.opendataloader_parser._package_available",
            return_value=(True, ""),
        ):
            ok, msg = opendataloader_available()
        self.assertFalse(ok)
        self.assertIn("Java", msg)


if __name__ == "__main__":
    unittest.main()
