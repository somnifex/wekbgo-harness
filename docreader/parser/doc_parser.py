import logging
import shutil
from pathlib import Path
from typing import Optional

from docreader.parser.archive_limits import ArchiveError
from docreader.parser.office_process import SandboxExecutor, convert_office
from docreader.models.document import Document
from docreader.parser.docx2_parser import Docx2Parser
from docreader.parser.docx_merge import fill_vertical_merged_cells_docx
from docreader.utils.tempfile import TempFileContext

logger = logging.getLogger(__name__)


class DocParser(Docx2Parser):
    """DOC document parser"""

    def __init__(self, *args, **kwargs):
        """Initialize DOC parser with sandbox executor"""
        super().__init__(*args, **kwargs)
        self.sandbox_executor = SandboxExecutor()

    def parse_into_text(self, content: bytes) -> Document:
        logger.info(f"Parsing DOC document, content size: {len(content)} bytes")

        handle_chain = [
            # 1. Try to convert to docx format to extract images
            self._parse_with_docx,
            # 2. If image extraction is not needed or conversion failed,
            # try using antiword to extract text
            self._parse_with_antiword,
        ]

        # Save byte content as a temporary file, preserving .wps so LibreOffice
        # can match both MS Word 97-2003 (Kingsoft WPS) and libwps filters.
        ft = (self.file_type or "doc").lower().lstrip(".")
        suffix = ".wps" if ft == "wps" else ".doc"
        with TempFileContext(content, suffix) as temp_file_path:
            for handle in handle_chain:
                try:
                    document = handle(temp_file_path)
                    if document:
                        return document
                except ArchiveError:
                    raise
                except Exception as e:
                    logger.warning(f"Failed to parse DOC with {handle.__name__} {e}")

            return Document(content="")

    def convert_bytes_to_docx(self, content: bytes) -> Optional[bytes]:
        """Convert legacy DOC/WPS bytes to DOCX via LibreOffice."""
        ft = (self.file_type or "doc").lower().lstrip(".")
        suffix = ".wps" if ft == "wps" else ".doc"
        with TempFileContext(content, suffix) as temp_file_path:
            return self._try_convert_doc_to_docx(temp_file_path)

    def _parse_with_docx(self, temp_file_path: str) -> Document:
        logger.info("Multimodal enabled, attempting to extract images from DOC")

        docx_content = self._try_convert_doc_to_docx(temp_file_path)
        if not docx_content:
            raise RuntimeError("Failed to convert DOC to DOCX")

        # The child parsers retain the DOC type, so their DOCX-only merge
        # preprocessing does not run for these converted bytes.
        docx_content = fill_vertical_merged_cells_docx(docx_content)
        logger.info("Successfully converted DOC to DOCX, using DocxParser")
        # Use existing DocxParser to parse the converted docx
        document = super(Docx2Parser, self).parse_into_text(docx_content)
        logger.info(f"Extracted {len(document.content)} characters using DocxParser")
        return document

    def _parse_with_antiword(self, temp_file_path: str) -> Document:
        logger.info("Attempting to parse DOC file with antiword")

        # Check if antiword is installed
        antiword_path = shutil.which("antiword")
        if not antiword_path:
            raise RuntimeError("antiword not found in PATH")

        # Use antiword to extract text directly in sandbox
        cmd = [antiword_path, temp_file_path]
        logger.info("Executing antiword in offline sandbox")

        stdout, stderr, returncode = self.sandbox_executor.execute_in_sandbox(cmd)

        if returncode != 0:
            raise RuntimeError(
                f"antiword extraction failed: {stderr.decode('utf-8', errors='ignore')}"
            )
        text = stdout.decode("utf-8", errors="ignore")
        logger.info(f"Successfully extracted {len(text)} characters using antiword")
        return Document(content=text)

    def _try_convert_doc_to_docx(self, doc_path: str) -> Optional[bytes]:
        source = Path(doc_path)
        data = source.read_bytes()
        if not data.startswith((b"\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1", b"{\\rtf")):
            raise ValueError("Unknown DOC container")
        suffix = ".rtf" if data.startswith(b"{\\rtf") else source.suffix
        return convert_office(data, suffix, "docx", timeout=60)
