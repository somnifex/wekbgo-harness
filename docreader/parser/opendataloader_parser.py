"""PDF parser backed by OpenDataLoader PDF (Apache-2.0).

Requires Java 11+ on PATH and the ``opendataloader-pdf`` Python package.
Each ``convert()`` spawns a JVM; concurrency is limited via
``DOCREADER_ODL_MAX_WORKERS``.

Hybrid mode (``docling-fast``, etc.) needs a running
``opendataloader-pdf-hybrid`` server — configure ``DOCREADER_ODL_HYBRID_URL``.
"""

from __future__ import annotations

import base64
import io
import hashlib
from collections import Counter

from PIL import Image
from docreader.parser.stream import ParsedDocumentStream, StreamedImage
import html
import logging
import os
import re
import shutil
import tempfile
import urllib.error
import urllib.request
from typing import Any, Dict, Mapping, Optional, Tuple

from docreader.config import CONFIG
from docreader.models.document import Document
from docreader.parser.base_parser import BaseParser
from docreader.parser.concurrency import parser_worker_limit
from docreader.utils.ssrf import is_ssrf_safe_url

logger = logging.getLogger(__name__)

_MIN_CHARS_PER_PAGE = 20
_IMAGE_SUFFIXES = (".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp")
_IMAGE_RE = re.compile(r"""!\[([^\]]*)\]\(([^)]+)\)|<img\b[^>]*?\bsrc\s*=\s*(["'])(.*?)\3[^>]*>""", re.I)
_IMAGE_FILE_NUM_RE = re.compile(r"^imageFile(\d+)\.", re.I)


class _NoRedirectHandler(urllib.request.HTTPRedirectHandler):
    """Health probes never need redirects; refusing them closes redirect SSRF."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def _override_str(overrides: Optional[Mapping[str, Any]], key: str, default: str = "") -> str:
    if overrides:
        v = overrides.get(key)
        if v is not None and str(v).strip() != "":
            return str(v).strip()
    return default


def _override_bool(overrides: Optional[Mapping[str, Any]], key: str, default: bool) -> bool:
    if overrides:
        v = overrides.get(key)
        if v is not None and str(v).strip() != "":
            return str(v).strip().lower() in {"1", "true", "yes", "y", "on"}
    return default


def _java_available() -> Tuple[bool, str]:
    if not shutil.which("java"):
        return False, "需要 Java 11+（JRE），请安装并在 PATH 中配置 java"
    return True, ""


def _package_available() -> Tuple[bool, str]:
    try:
        import opendataloader_pdf  # noqa: F401
    except ImportError as e:
        return False, f"opendataloader-pdf 未安装: {e}"
    return True, ""


def _ping_hybrid(
    url: str,
    *,
    timeout_sec: float = 5.0,
    retries: int = 3,
    retry_delay_sec: float = 2.0,
) -> Tuple[bool, str]:
    import time

    base = url.rstrip("/")
    health_url = f"{base}/health"
    safe, reason = is_ssrf_safe_url(health_url)
    if not safe:
        return False, f"OpenDataLoader hybrid URL 被 SSRF 防护拦截: {reason}"

    opener = urllib.request.build_opener(_NoRedirectHandler())
    last_err = ""
    for attempt in range(max(1, retries)):
        try:
            req = urllib.request.Request(health_url, method="GET")
            with opener.open(req, timeout=timeout_sec) as resp:
                if 200 <= resp.status < 300:
                    return True, ""
                last_err = f"hybrid 健康检查 HTTP {resp.status}: {health_url}"
        except urllib.error.URLError as e:
            last_err = f"无法连接 OpenDataLoader hybrid 服务 ({health_url}): {e}"
        except Exception as e:
            last_err = f"hybrid 健康检查失败: {e}"
        if attempt + 1 < retries:
            time.sleep(retry_delay_sec)
    hint = (
        "；若刚执行 make dev-start --odl-hybrid，请等待镜像构建/服务就绪"
        "（docker logs WeKBGo-odl-hybrid）"
    )
    return False, last_err + hint


def opendataloader_available(
    overrides: Optional[Mapping[str, Any]] = None,
    quick: bool = False,
) -> Tuple[bool, str]:
    """Registry / ListEngines availability probe.

    When ``quick`` is set the hybrid health check uses a single short-timeout
    attempt with no retries, so it can be used for fast status listing without
    blocking on long retry/backoff loops. Parsing keeps the patient retry
    behavior to tolerate a hybrid service that is still starting up.
    """
    ok, msg = _java_available()
    if not ok:
        return False, msg
    ok, msg = _package_available()
    if not ok:
        return False, msg

    hybrid = _resolve_hybrid(overrides)
    if hybrid and hybrid.lower() not in ("off", ""):
        url = _resolve_hybrid_url(overrides)
        if url:
            if quick:
                return _ping_hybrid(url, retries=1, timeout_sec=2.0)
            return _ping_hybrid(url, retries=6, retry_delay_sec=5.0, timeout_sec=5.0)
    return True, ""


def _resolve_hybrid(overrides: Optional[Mapping[str, Any]] = None) -> str:
    return _override_str(overrides, "odl_hybrid", CONFIG.odl_hybrid)


def _resolve_hybrid_url(overrides: Optional[Mapping[str, Any]] = None) -> str:
    return _override_str(overrides, "odl_hybrid_url", CONFIG.odl_hybrid_url)


def _find_markdown_file(output_dir: str, pdf_stem: str) -> str:
    candidates = []
    for root, _, files in os.walk(output_dir):
        for name in files:
            if name.lower().endswith(".md"):
                path = os.path.join(root, name)
                candidates.append(path)
    if not candidates:
        raise FileNotFoundError(f"OpenDataLoader 未在 {output_dir} 生成 markdown 文件")
    for path in candidates:
        base = os.path.splitext(os.path.basename(path))[0]
        if base == pdf_stem or base.startswith(pdf_stem):
            return path
    candidates.sort(key=lambda p: os.path.getmtime(p), reverse=True)
    return candidates[0]


def _normalize_odl_image_url(raw: str) -> str:
    """OpenDataLoader wraps paths as ``<images/foo.png>``; storage may HTML-escape them."""
    s = html.unescape((raw or "").strip())
    s = s.replace("&lt;", "<").replace("&gt;", ">").replace("&amp;", "&")
    s = s.strip().strip("<>").strip().strip('"').strip("'")
    if s.startswith("./"):
        s = s[2:]
    return s.replace("\\", "/")


def _canonical_image_ref(abs_path: str, output_dir: str) -> str:
    """Use ``images/<file>`` keys to match OpenDataLoader markdown conventions."""
    rel = os.path.relpath(abs_path, output_dir).replace("\\", "/")
    name = os.path.basename(abs_path)
    if rel.startswith("images/"):
        return rel
    return f"images/{name}"


def _collect_images_under_output(output_dir: str) -> Dict[str, str]:
    """Index paths only. Unreferenced files are never opened."""
    files = {}
    for root, _, names in os.walk(output_dir):
        for name in names:
            path = os.path.join(root, name)
            if name.lower().endswith(_IMAGE_SUFFIXES) and not os.path.islink(path):
                files.setdefault(_canonical_image_ref(path, output_dir), path)
    return files


def _register_image_alias(aliases: Dict[str, str], alias: str, canonical: str) -> None:
    key = _normalize_odl_image_url(alias)
    if key:
        aliases[key] = canonical


def _build_path_alias_map(images: Dict[str, str]) -> Dict[str, str]:
    """Map ODL markdown spellings (angle brackets, entities, basenames) to dict keys."""
    aliases: Dict[str, str] = {}
    for ref in images:
        base = os.path.basename(ref)
        variants = [
            ref,
            base,
            f"images/{base}",
            f"<{ref}>",
            f"<images/{base}>",
            f"&lt;{ref}&gt;",
            f"&lt;images/{base}&gt;",
        ]
        for variant in variants:
            _register_image_alias(aliases, variant, ref)
    return aliases


def _resolve_image_ref(url: str, aliases: Dict[str, str]) -> Optional[str]:
    key = _normalize_odl_image_url(url)
    if not key or key.startswith("data:"):
        return None
    if key in aliases:
        return aliases[key]
    base = os.path.basename(key)
    for candidate in (base, f"images/{base}"):
        if candidate in aliases:
            return aliases[candidate]
    m = _IMAGE_FILE_NUM_RE.match(base)
    if m:
        num = int(m.group(1))
        numbered = []
        for ref in {aliases[k] for k in aliases}:
            bm = _IMAGE_FILE_NUM_RE.match(os.path.basename(ref))
            if bm:
                numbered.append((int(bm.group(1)), ref))
        numbered.sort(key=lambda x: x[0])
        for n, ref in numbered:
            if n == num:
                return ref
        if numbered and 1 <= num <= len(numbered):
            return numbered[num - 1][1]
    return None


def _references(markdown: str, paths: Dict[str, str]):
    aliases = _build_path_alias_map(paths)
    for match in _IMAGE_RE.finditer(markdown):
        raw = match[2] or match[4] or ""
        if not raw.strip():
            continue
        url = raw.strip().split()[0] if match[2] else html.unescape(raw.strip())
        if "://" in url or url.startswith("//"):
            continue
        ref = _resolve_image_ref(url, aliases)
        if ref:
            yield match, ref


def _rewrite_markdown_image_refs(markdown: str, images: Dict[str, str], selected=None) -> str:
    parts = []
    end = 0
    for match, ref in _references(markdown, images):
        parts.append(markdown[end:match.start()])
        target = ref if selected is None else selected.get(ref)
        if target:
            if match[2]:
                parts.append(f"![{match[1]}]({target})")
            else:
                parts.append(markdown[match.start():match.start(4)] + target + markdown[match.end(4):match.end()])
        end = match.end()
    parts.append(markdown[end:])
    return "".join(parts)


def _select_images(markdown: str, output_dir: str):
    paths = _collect_images_under_output(output_dir)
    references = Counter(ref for _, ref in _references(markdown, paths))
    counts = Counter()
    digests = {}
    sizes = {}
    limit = CONFIG.odl_max_image_mb << 20
    for ref, count in references.items():
        try:
            with open(paths[ref], "rb") as source:
                data = source.read(limit + 1)
            if not data or len(data) > limit:
                continue
            with Image.open(io.BytesIO(data)) as image:
                if max(image.size) < 64:
                    continue
        except (OSError, ValueError, Image.DecompressionBombError):
            continue
        key = hashlib.sha256(data).digest()
        counts[key] += count
        sizes[key] = len(data)
        digests[ref] = key
    # Count every alias before spending a slot, including late watermarks.
    budget = CONFIG.odl_max_total_image_mb << 20
    threshold = CONFIG.odl_repeat_image_threshold
    canonical = {}
    selected = {}
    for ref, key in digests.items():
        if key not in canonical:
            if threshold and counts[key] >= threshold:
                continue
            if sizes[key] > budget or len(canonical) >= CONFIG.odl_max_images:
                continue
            budget -= sizes[key]
            canonical[key] = ref
        selected[ref] = canonical[key]
    text = _rewrite_markdown_image_refs(markdown, paths, selected)
    return text, {ref: paths[ref] for ref in canonical.values()}


def _run_convert(
    pdf_path: str,
    output_dir: str,
    image_dir: str,
    overrides: Optional[Mapping[str, Any]] = None,
) -> None:
    import opendataloader_pdf

    kwargs: Dict[str, Any] = {
        "input_path": pdf_path,
        "output_dir": output_dir,
        "format": "markdown",
        "image_output": "external",
        "image_dir": image_dir,
        "quiet": True,
        "markdown_with_html": _override_bool(
            overrides, "odl_markdown_with_html", CONFIG.odl_markdown_with_html
        ),
    }
    hybrid = _resolve_hybrid(overrides)
    if hybrid and hybrid.lower() not in ("off", ""):
        kwargs["hybrid"] = hybrid
        hybrid_url = _resolve_hybrid_url(overrides)
        if hybrid_url:
            safe, reason = is_ssrf_safe_url(hybrid_url)
            if not safe:
                raise RuntimeError(
                    f"OpenDataLoader hybrid URL 被 SSRF 防护拦截: {reason}"
                )
            kwargs["hybrid_url"] = hybrid_url
        hybrid_mode = _override_str(overrides, "odl_hybrid_mode", CONFIG.odl_hybrid_mode)
        if hybrid_mode:
            kwargs["hybrid_mode"] = hybrid_mode
        if _override_bool(overrides, "odl_hybrid_fallback", CONFIG.odl_hybrid_fallback):
            kwargs["hybrid_fallback"] = True

    opendataloader_pdf.convert(**kwargs)


class OpenDataLoaderParser(BaseParser):
    """Parse PDFs with OpenDataLoader (layout-aware markdown + external images)."""

    def __init__(self, *args: Any, **kwargs: Any):
        self._engine_overrides: Dict[str, Any] = {
            k: v
            for k, v in kwargs.items()
            if k.startswith("odl_")
        }
        super().__init__(*args, **kwargs)

    def parse_into_text(self, content: bytes) -> Document:
        with self.parse_stream(content) as stream:
            for image in stream.images:
                stream.document.images[image.ref_path] = base64.b64encode(image.image_data).decode("ascii")
            return stream.document

    def parse_stream(self, content: bytes) -> ParsedDocumentStream:
        frames = self._frames(content)
        document, count = next(frames)
        return ParsedDocumentStream(document=document, image_count=count, images=frames)

    def _frames(self, content: bytes):
        ok, msg = opendataloader_available(self._engine_overrides)
        if not ok:
            raise RuntimeError(msg)

        safe_name = os.path.basename(self.file_name) or "document.pdf"
        if not safe_name.lower().endswith(".pdf"):
            safe_name = f"{os.path.splitext(safe_name)[0] or 'document'}.pdf"
        pdf_stem = os.path.splitext(safe_name)[0]

        with tempfile.TemporaryDirectory(prefix="wekbgo-odl-") as tmp_dir:
            pdf_path = os.path.join(tmp_dir, safe_name)
            with open(pdf_path, "wb") as target:
                target.write(content)
            image_dir = os.path.join(tmp_dir, "images")
            os.mkdir(image_dir)
            with parser_worker_limit("opendataloader", CONFIG.odl_max_workers):
                _run_convert(pdf_path, tmp_dir, image_dir, overrides=self._engine_overrides)
            with open(_find_markdown_file(tmp_dir, pdf_stem), encoding="utf-8", errors="replace") as source:
                text = source.read(CONFIG.odl_max_content_chars or -1)
            if len(text.strip()) < _MIN_CHARS_PER_PAGE and not CONFIG.odl_max_content_chars:
                from docreader.parser.pdf_parser import PDFScannedParser

                scanned = PDFScannedParser(file_name=self.file_name, file_type=self.file_type)
                with scanned.parse_stream(content, max_pages=CONFIG.odl_max_images) as stream:
                    yield stream.document, stream.image_count
                    yield from stream.images
                return
            text, paths = _select_images(text, tmp_dir)
            yield Document(content=text, metadata={
                "parser_engine": "opendataloader",
                "odl_hybrid": _resolve_hybrid(self._engine_overrides) or "off",
            }), len(paths)
            for ref, path in paths.items():
                with open(path, "rb") as source:
                    data = source.read((CONFIG.odl_max_image_mb << 20) + 1)
                if len(data) > CONFIG.odl_max_image_mb << 20:
                    raise ValueError("OpenDataLoader image changed after selection")
                yield StreamedImage(ref, data)
