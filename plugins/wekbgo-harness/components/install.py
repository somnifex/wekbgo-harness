"""通过 DSH 的 CPython 3.12 在独立环境安装本地组件。"""
import argparse
import os
from pathlib import Path
import platform
import subprocess
import sys


HERE = Path(__file__).resolve().parent
GROUPS = ('documents', 'ocr', 'vectors')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--groups', nargs='+', choices=GROUPS, default=GROUPS)
    parser.add_argument('--download', action='store_true', help='仅下载锁定的安装文件')
    parser.add_argument('--target', type=Path, default=Path(os.environ['LOCALAPPDATA']) / 'WeKBGo-Harness' / 'cp312')
    args = parser.parse_args()
    if sys.version_info[:2] != (3, 12) or sys.platform != 'win32' or platform.machine().lower() != 'amd64':
        parser.error('需要 Windows x64 版 Python 3.12')
    wheels = HERE / 'wheels'
    requirements = ['--only-binary=:all:', '--require-hashes']
    for group in args.groups:
        requirements.extend(['-r', str(HERE / (group + '.txt'))])
    pip = ['-I', '-B', '-m', 'pip', '--isolated', '--disable-pip-version-check', '--no-cache-dir']
    if args.download:
        subprocess.run([sys.executable, *pip, 'download', '-d', wheels, *requirements], check=True)
        return
    if not wheels.is_dir():
        parser.error('缺少离线安装文件')
    target = args.target.resolve()
    python = target / 'Scripts' / 'python.exe'
    if not target.exists():
        subprocess.run([sys.executable, '-I', '-B', '-m', 'venv', target], check=True)
    elif not python.is_file() or not (target / 'pyvenv.cfg').is_file():
        parser.error('目标目录已存在且不属于 Python 虚拟环境')
    subprocess.run([python, *pip, 'install', '--no-index', '--find-links', wheels, *requirements], check=True)
    subprocess.run([python, *pip, 'check'], check=True)
    (target / '.ready').write_text('cp312-win_amd64\n', encoding='ascii')
    print('组件安装完成，请重新启动 DeepSeek Harness。')


if __name__ == '__main__':
    main()
