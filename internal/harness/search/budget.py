"""Return exclusive code-point boundaries, counting special tokens and the prefix."""
import hashlib
import json
from pathlib import Path
import sys

from tokenizers import Tokenizer

source = Path(sys.argv[1]).read_bytes()
if hashlib.sha256(source).hexdigest() != sys.argv[2]:
    raise ValueError('changed tokenizer')
tok = Tokenizer.from_str(source.decode('utf8'))
if hasattr(tok, 'compile'):
    tok.padding = tok.truncation = None
    tok = tok.compile()
else:
    tok.no_padding()
    tok.no_truncation()
limit = int(sys.argv[3])


def boundaries(prefix, text):
    def fits(end):
        return len(tok.encode(prefix + text[start:end]).ids) <= limit

    if len(tok.encode(prefix).ids) >= limit:
        sys.exit(3)
    start = 0
    result = []
    while start < len(text):
        end = len(text)
        if not fits(end):
            low, high = start, end
            while high - low > 1:
                mid = (low + high) // 2
                if fits(mid):
                    low = mid
                else:
                    high = mid
            end = low
            for sep in ('\r\n\r\n', '\n\n', '\n'):
                pos = text.rfind(sep, start, low)
                if pos > start and fits(pos + len(sep)):
                    end = pos + len(sep)
                    break
            if end > start and text[end-1:end+1] == '\r\n':
                end -= 1
        if end <= start or not fits(end):
            sys.exit(3)
        result.append(end)
        start = end
    return result


print(json.dumps([boundaries(*pair) for pair in json.load(sys.stdin.buffer)]))
