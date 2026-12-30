"""从隔离测试的本机缓存汇总证据，不读取凭据或保存正文。"""
import argparse
import collections
from contextlib import closing
import datetime
import hashlib
import json
from pathlib import Path
import shutil
import sqlite3
import time


def read_report(path):
    try:
        return json.loads(path.read_text(encoding='utf-8'))
    except (OSError, ValueError):
        return {}


def copy_changed(source, destination):
    if not source.exists():
        return
    for path in source.rglob('*'):
        if not path.is_file():
            continue
        target = destination / path.relative_to(source)
        if target.exists() and target.stat().st_size == path.stat().st_size and target.stat().st_mtime_ns == path.stat().st_mtime_ns:
            continue
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(path, target)


def box_valid(box):
    return (isinstance(box, list) and len(box) == 4 and all(isinstance(v, (int, float)) for v in box)
            and 0 <= box[0] < box[2] <= 1 and 0 <= box[1] < box[3] <= 1)


def inspect_file(doc, media):
    pages = doc['pages']
    issues, missing, corrupt, invalid = [], [], [], []
    statuses = collections.Counter()
    assets = set()
    for page in pages:
        n = page['number']
        if page.get('review'):
            issues.append(dict(page=n, kind='page', reason=page.get('issue')))
        if page.get('figureIssue'):
            issues.append(dict(page=n, kind='location', reason=page['figureIssue']))
        for f in page.get('figures', []):
            status = f.get('status', 'unknown')
            statuses[status] += 1
            box, crop, asset = f.get('box'), f.get('crop', f.get('box')), f.get('asset', '')
            if (not box_valid(box) or not box_valid(crop) or f.get('page') != n or
                    any(crop[i] > box[i] or crop[i+2] < box[i+2] for i in range(2)) or
                    status == 'ready' and not f.get('description', '').strip()):
                invalid.append(f.get('id'))
            if not asset:
                missing.append(f.get('id'))
            elif asset not in assets:
                assets.add(asset)
                if len(asset) != 64 or any(c not in '0123456789abcdef' for c in asset):
                    corrupt.append(f.get('id'))
                else:
                    path = media / asset[:2] / (asset + '.png')
                    if not path.is_file():
                        missing.append(asset)
                    else:
                        with path.open('rb') as stream:
                            if hashlib.file_digest(stream, 'sha256').hexdigest() != asset:
                                corrupt.append(asset)
            if status != 'ready':
                reason = f.get('issue') or '描述或位置待核对'
                issues.append(dict(page=n, id=f.get('id'), kind='figure', status=status, reason=reason, box=box))
    return dict(revision=doc.get('hash'), pages=len(pages), blankPages=sum(bool(p.get('blank')) for p in pages),
                reviewPages=sum(bool(p.get('review')) for p in pages), figures=sum(statuses.values()), statuses=dict(statuses),
                assets=len(assets), missingAssets=missing, corruptAssets=corrupt, invalid=invalid, issues=issues, failures=[i for i in issues if i.get("status") == "failed"])


def audit(vault, baseline, cache):
    files, errors = [], []
    state = collections.Counter()
    paths = {(f.get('job') or {}).get('revision'): f['path'] for f in baseline.get('files', [])}
    failures = []
    if not paths or None in paths:
        errors.append('报告缺少文件或版本')
    for source in sorted((vault / '.wekbgo' / 'parsed').glob('*.json')):
        try:
            stamp = source.stat().st_mtime_ns
            if source not in cache or cache[source][0] != stamp:
                row = inspect_file(json.loads(source.read_text(encoding='utf8')), vault / '.wekbgo' / 'media')
                cache[source] = stamp, row
            row = cache[source][1]
            if not row['revision']:
                raise ValueError('缓存版本不符')
            files.append(dict(row, path=paths.get(row['revision'])))
            state.update(row['statuses'])
        except (OSError, ValueError, KeyError, TypeError, AttributeError) as error:
            errors.append(source.name)
            failures.append(dict(file=source.name, kind='cache', reason=type(error).__name__))
            continue
        for issue in row.get('failures', []):
            failures.append(dict(file=paths.get(row['revision']), scope='figure', **issue))
    missing = set(paths) - {None} - {row['revision'] for row in files}
    for revision in sorted(missing):
        errors.append(revision)
        failures.append(dict(file=paths[revision], kind='cache', reason='缺少有效缓存'))
    summary = dict(files=len(files), pages=sum(f['pages'] for f in files), figures=dict(state), errors=errors)
    for key in ['missingAssets', 'corruptAssets', 'invalid']:
        summary[key] = sum(len(f[key]) for f in files)
    return dict(updated=datetime.datetime.now(datetime.timezone.utc).isoformat(), files=files, failures=failures,
                summary=summary, batchState=baseline.get('state'))


def check_index(vault, baseline):
    """只检查静止快照。按版本、页码和图号去重，允许同图描述拆成多个块。"""
    root = vault / '.wekbgo'
    expected = {(f['job']['path'], f['job']['revision']) for f in baseline['files']}
    with closing(sqlite3.connect((root / 'index.sqlite').as_uri() + '?mode=ro', uri=True)) as db:
        docs = set(db.execute('SELECT path, revision FROM docs'))
        pages = db.execute('SELECT count(*) FROM (SELECT DISTINCT path, page FROM chunks)').fetchone()[0]
        rows = db.execute('SELECT path, page, source FROM chunks JOIN sources USING(id)')
        indexed = {(path, page, data['attachment']) for path, page, raw in rows
                   if (data := json.loads(raw)).get('attachment')}
    by_revision = collections.defaultdict(list)
    for path, revision in expected:
        by_revision[revision].append(path)
    ready = set()
    for source in (root / 'parsed').glob('*.json'):
        doc = json.loads(source.read_bytes())
        for path in by_revision[doc['hash']]:
            for page in doc['pages']:
                ready.update((path, page['number'], f['id']) for f in page.get('figures', []) if f['status'] == 'ready')
    return dict(documents=len(docs), indexedPages=pages, indexedFigures=len(indexed),
                documentMismatches=len(expected ^ docs), missingFigures=len(ready - indexed),
                unexpectedFigures=len(indexed - ready))


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('vault', type=Path)
    parser.add_argument('report', type=Path)
    parser.add_argument('output', type=Path)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--watch', action='store_true')
    mode.add_argument('--check-index', action='store_true', help='核对整批导入后的静止快照与文本索引')
    parser.add_argument('--snapshot', type=Path)
    args = parser.parse_args()
    args.vault = args.vault.resolve()
    cache, previous = {}, None
    if not args.vault.is_dir():
        parser.error('找不到隔离知识库')
    while args.vault.exists():
        baseline = read_report(args.report)
        stamp = (baseline.get('state'), len(baseline.get('files', [])))
        if stamp != previous and (baseline or not args.watch):
            result = audit(args.vault, baseline, cache)
            if args.check_index and not result['summary']['errors']:
                index = check_index(args.vault, baseline)
                result['summary']['index'] = index
                for key in ('documentMismatches', 'missingFigures', 'unexpectedFigures'):
                    if index[key]:
                        result['summary']['errors'].append(key)
            args.output.write_text(json.dumps(result, ensure_ascii=False, indent=2), encoding='utf8')
            print(json.dumps(result['summary'], ensure_ascii=False), flush=True)
            if args.snapshot:
                dest = args.snapshot.resolve()
                (dest / '.wekbgo').mkdir(parents=True, exist_ok=True)
                with closing(sqlite3.connect((args.vault / '.wekbgo' / 'index.sqlite').as_uri() + '?mode=ro', uri=True)) as src:
                    with closing(sqlite3.connect(dest / '.wekbgo' / 'index.sqlite')) as db:
                        src.backup(db)
                for folder in ['资料', '.wekbgo/parsed', '.wekbgo/media', '.wekbgo/jobs']:
                    copy_changed(args.vault / folder, dest / folder)
            previous = stamp
        if not args.watch or stamp[0] in ('failed', 'complete', 'stopped'):
            break
        time.sleep(5)
    if previous is None:
        raise SystemExit('没有可供审计的报告')
    if any(result['summary'][key] for key in ('errors', 'missingAssets', 'corruptAssets', 'invalid')):
        raise SystemExit(1)


if __name__ == '__main__':
    main()
