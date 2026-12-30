from contextlib import closing
import json
import runpy
import sqlite3
import tempfile
import unittest
from pathlib import Path


module = runpy.run_path(str(Path(__file__).with_name('bulk-audit.py')))
audit = module['audit']
check_index = module['check_index']


class AuditTest(unittest.TestCase):
    def test_index_matches_revision_and_page_and_excludes_review(self):
        with tempfile.TemporaryDirectory() as tmp:
            vault = Path(tmp)
            root = vault / '.wekbgo'
            (root / 'parsed').mkdir(parents=True)
            report = {'files': [{'job': {'revision': 'abc', 'path': 'a.pdf'}}]}
            figures = [dict(id='a', status='ready'), dict(id='b', status='review')]
            doc = dict(hash='abc', pages=[dict(number=1, figures=figures)])
            (root / 'parsed' / 'a.json').write_text(json.dumps(doc), encoding='utf8')
            with closing(sqlite3.connect(root / 'index.sqlite')) as db:
                db.executescript('''
                    CREATE TABLE docs(path, revision);
                    CREATE TABLE chunks(id, path, page);
                    CREATE TABLE sources(id, source);
                    INSERT INTO docs VALUES ('a.pdf','abc');
                    INSERT INTO chunks VALUES (1,'a.pdf',1),(2,'a.pdf',1);
                    INSERT INTO sources VALUES (1,'{"attachment":"a"}'),(2,'{"attachment":"a"}');
                ''')
                self.assertEqual(check_index(vault, report), dict(documents=1, indexedPages=1, indexedFigures=1,
                                 documentMismatches=0, missingFigures=0, unexpectedFigures=0))
                db.execute('UPDATE docs SET revision = ?', ('other',))
                db.execute('UPDATE chunks SET page = 2 WHERE id = 1')
                db.execute('UPDATE sources SET source = ? WHERE id = 2', (json.dumps(dict(attachment='b')),))
                db.commit()
                result = check_index(vault, report)
                self.assertGreater(result['documentMismatches'], 0)
                self.assertEqual(result['missingFigures'], 1)
                self.assertEqual(result['unexpectedFigures'], 2)

    def test_missing_and_broken_cache(self):
        with tempfile.TemporaryDirectory() as tmp:
            vault = Path(tmp)
            parsed = vault / '.wekbgo' / 'parsed'
            parsed.mkdir(parents=True)
            report = {'files': [{'job': {'revision': 'abc'}, 'path': 'a.pdf'}]}
            self.assertTrue(audit(vault, report, {})['summary']['errors'])
            (parsed / 'bad.json').write_text('{')
            result = audit(vault, report, {})
            self.assertEqual(result['summary']['files'], 0)
            self.assertIn('abc', result['summary']['errors'])
            figure = dict(id='f', status='failed', description='裁剪', issue='连接中断')
            doc = dict(hash='abc', pages=[dict(number=1, figures=[figure])])
            (parsed / 'a.json').write_text(json.dumps(doc))
            result = audit(vault, report, {})
            self.assertEqual(result['summary']['errors'], ['bad.json'])
            reasons = [f['reason'] for f in result['failures'] if f.get('scope') == 'figure']
            self.assertEqual(reasons, ['连接中断'])


if __name__ == '__main__':
    unittest.main()
