#!/usr/bin/python3
"""Update the NR relock WebUI and passive selection helper on a C2000 Ultra."""
import argparse
from contextlib import ExitStack
import fcntl
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import time

HELPER = 'usr/libexec/cell-preference'
BACKUP = 'overlay/ultra-hotfix-backups/nr-relock-20261204-r1'
CONFIG = ('etc/config/at-webserver', 'www/5700/config.json')
RELEASE = 'ultra-maintenance-20261204-1'


def digest(path):
    hasher = hashlib.sha256()
    with path.open('rb') as stream:
        for block in iter(lambda: stream.read(256 * 1024), b''):
            hasher.update(block)
    return hasher.hexdigest()


def atomic(path, data, mode=0o600):
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    fd, name = tempfile.mkstemp(prefix='.nr-relock-', dir=path.parent)
    try:
        with os.fdopen(fd, 'wb') as stream:
            os.fchmod(stream.fileno(), mode)
            stream.write(data)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(name, path)
    finally:
        Path(name).unlink(missing_ok=True)


def write_json(path, record):
    atomic(path, (json.dumps(record) + '\n').encode())


def system(args):
    return subprocess.run(args, capture_output=True, text=True, timeout=100, check=True).stdout


class Upgrade:
    def __init__(self, root, payload, call=system):
        self.root = root
        self.payload = payload
        self.call = call
        self.backup = root / BACKUP
        self.pending = self.backup / 'pending.json'
        self.record = self.backup / 'record.json'
        self.manifest = json.loads((payload / 'manifest.json').read_text())
        if self.manifest['release'] != RELEASE:
            raise ValueError('升级包版本不匹配')

    def validate_payload(self):
        for item in ('before', 'after'):
            meta = self.manifest[item]
            name = meta['package']
            if Path(name).name != name or digest(self.payload / name) != meta['package_sha256']:
                raise ValueError('软件包 SHA-256 校验失败')
        helper = self.payload / 'cell-preference'
        if digest(helper) != self.manifest['after']['helper_sha256']:
            raise ValueError('选区程序 SHA-256 校验失败')
        compile(helper.read_bytes(), str(helper), 'exec')

    def package_version(self):
        status = self.call(['opkg', 'status', 'at-webserver']).splitlines()
        return next((line[9:] for line in status if line.startswith('Version: ')), '')

    def matches_package(self, label):
        meta = self.manifest[label]
        if self.package_version() != meta['version']:
            return False
        for name, expected in meta['files'].items():
            path = self.root / name
            if not path.is_file() or digest(path) != expected:
                return False
        return True

    def state(self):
        package = next((i for i in ('after', 'before') if self.matches_package(i)), None)
        helper = self.root / HELPER
        actual = digest(helper) if helper.is_file() and not helper.is_symlink() else None
        version = next((i for i in ('after', 'before') if actual == self.manifest[i]['helper_sha256']), None)
        if not package or not version:
            raise ValueError('管理包或选区程序与支持的版本不匹配')
        return {'package': package, 'helper': version}

    def verify_package_files(self, label):
        source = self.payload / self.manifest[label]['package']
        with tarfile.open(source) as package:
            packed = package.extractfile('./data.tar.gz').read()
        with tarfile.open(fileobj=io.BytesIO(packed)) as data:
            for member in data:
                name = member.name.removeprefix('./')
                if member.isfile() and name not in CONFIG:
                    path = self.root / name
                    expected = hashlib.sha256(data.extractfile(member).read()).hexdigest()
                    if not path.is_file() or path.is_symlink() or digest(path) != expected:
                        raise ValueError('软件包文件有本地修改：' + name)

    def running(self):
        try:
            return bool(self.call(['pidof', 'at-webserver']).strip())
        except subprocess.CalledProcessError:
            return False

    def config_snapshot(self):
        saved = {}
        for name in CONFIG:
            path = self.root / name
            if path.is_symlink():
                raise ValueError('配置路径为符号链接：' + name)
            if path.exists():
                saved[name] = path.stat().st_mode & 0o777
                atomic(self.backup / 'transaction-config' / name, path.read_bytes())
            else:
                saved[name] = None
        return saved

    def preserve_config(self, saved):
        for name, mode in saved.items():
            path = self.root / name
            if mode is None:
                path.unlink(missing_ok=True)
            else:
                data = (self.backup / 'transaction-config' / name).read_bytes()
                if not path.is_file() or path.read_bytes() != data or (path.stat().st_mode & 0o777) != mode:
                    atomic(path, data, mode)

    def set_state(self, wanted, transaction):
        change_package = not self.matches_package(wanted['package'])
        if change_package:
            meta = self.manifest[wanted['package']]
            source = self.backup / meta['package']
            if not source.is_file():
                source = self.payload / meta['package']
            if digest(source) != meta['package_sha256']:
                raise ValueError('本地安装包 SHA-256 校验失败')
            flags = ['--force-downgrade'] if wanted['package'] == 'before' else []
            if self.package_version() == meta['version']:
                flags.append('--force-reinstall')
            self.call(['opkg', *flags, 'install', str(source)])
        self.preserve_config(transaction['config'])
        helper = self.root / HELPER
        expected = self.manifest[wanted['helper']]['helper_sha256']
        if not helper.is_file() or digest(helper) != expected:
            source = self.payload / 'cell-preference' if wanted['helper'] == 'after' else self.backup / 'previous-helper'
            if digest(source) != expected:
                raise ValueError('目标选区程序 SHA-256 校验失败')
            atomic(helper, source.read_bytes(), transaction['mode'])
        if change_package or transaction['service_change']:
            running = self.running()
            if transaction['running']:
                self.call(['/etc/init.d/at-webserver', 'restart' if running else 'start'])
                for _ in range(12):
                    if self.running():
                        break
                    time.sleep(1)
                else:
                    raise RuntimeError('Web 管理服务未恢复')
            elif running:
                self.call(['/etc/init.d/at-webserver', 'stop'])
        if self.state() != wanted:
            raise RuntimeError('安装内容回读校验失败')

    def transact(self, current, wanted):
        if current['package'] != wanted['package']:
            self.verify_package_files(current['package'])
        transaction = {'origin': current, 'running': self.running(), 'service_change': current['package'] != wanted['package'],
                       'mode': (self.root / HELPER).stat().st_mode & 0o777, 'config': self.config_snapshot()}
        write_json(self.pending, transaction)
        try:
            self.set_state(wanted, transaction)
        except Exception:
            self.set_state(current, transaction)
            self.pending.unlink()
            raise
        self.pending.unlink()

    def action(self, action):
        self.validate_payload()
        done = {'package': 'after', 'helper': 'after'}
        if action == 'check':
            if self.pending.exists():
                return {'pending': True}
            return self.state()
        with ExitStack() as locks:
            for name in ('tmp/cell-preference.lock', 'overlay/at-webserver/scan-session.json.lock'):
                path = self.root / name
                path.parent.mkdir(parents=True, mode=0o700, exist_ok=True)
                guard = locks.enter_context(path.open('a'))
                fcntl.flock(guard, fcntl.LOCK_EX | fcntl.LOCK_NB)
            if any((self.root / n).exists() for n in ('overlay/at-webserver/scan-session.json', 'overlay/cell-preference/pending.json')):
                raise RuntimeError('蜂窝操作正在进行，请在其结束后安装')
            if self.pending.exists():
                interrupted = json.loads(self.pending.read_text())
                self.set_state(interrupted['origin'], interrupted)
                self.pending.unlink()
            current = self.state()
            if action == 'apply' and current == done:
                return {'changed': False, 'state': current}
            if action == 'rollback' and not self.record.exists():
                if current == {'package': 'before', 'helper': 'before'}:
                    return {'changed': False, 'state': current}
                raise ValueError('缺少本升级包的安装前记录')
            if action == 'apply' and not self.record.exists():
                self.backup.mkdir(parents=True, exist_ok=True, mode=0o700)
                original = self.manifest[current['package']]['package']
                atomic(self.backup / original, (self.payload / original).read_bytes())
                atomic(self.backup / 'previous-helper', (self.root / HELPER).read_bytes())
                write_json(self.record, current)
            original = json.loads(self.record.read_text())
            wanted = done if action == 'apply' else original
            if current == wanted:
                return {'changed': False, 'state': current}
            if action == 'apply' and current != original:
                raise ValueError('安装前状态已更改，请核对软件版本')
            self.transact(current, wanted)
            return {'changed': True, 'state': wanted, 'backup': '/' + BACKUP}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('action', choices=('check', 'apply', 'rollback'))
    args = parser.parse_args()
    board = Path('/tmp/sysinfo/board_name').read_text().strip()
    if board not in ('NRadio-C2000MAX-Ultra', 'NRadio-C2000Ultra') or '25.12' not in Path('/etc/openwrt_release').read_text():
        raise ValueError('需要 NRadio C2000Ultra 的 25.12 系统')
    result = Upgrade(Path('/'), Path(__file__).resolve().parent).action(args.action)
    print(json.dumps(result, ensure_ascii=False))


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        raise SystemExit(str(error))
