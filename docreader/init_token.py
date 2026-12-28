"""Initialize a token just once on the private DocReader volume."""
import os
import secrets
import tempfile
from pathlib import Path


def initialize(path: Path) -> None:
    if not path.exists():
        with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as tmp:
            tmp.write(secrets.token_hex(32).encode("ascii"))
        try:
            if os.name == "posix":
                os.chmod(tmp.name, 0o444)
            os.link(tmp.name, path)
        except FileExistsError:
            pass  # another initializer published the complete file first
        finally:
            os.unlink(tmp.name)
    if not path.read_text(encoding="ascii").strip():
        raise ValueError("Empty DocReader token file")


if __name__ == "__main__":
    initialize(Path(os.environ.get("DOCREADER_TOKEN_FILE", "/run/docreader-auth/token")))
