#!/usr/bin/env python3
import importlib.util
import io
import json
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().parents[1] / 'scripts/ultra-nr-relock-upgrade.py'
spec = importlib.util.spec_from_file_location('relock_upgrade', SCRIPT)
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


def packed(files):
    blob = io.BytesIO()
    with tarfile.open(fileobj=blob, mode='w:gz') as tar:
        for name, body in files.items():
            item = tarfile.TarInfo('./' + name)
            item.size = len(body)
            tar.addfile(item, io.BytesIO(body))
    return blob.getvalue()


class RelockUpgradeTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name) / 'root'
        payload = Path(temp.name) / 'payload'
        payload.mkdir()
        self.version = 'before'
        self.running = True
        self.installs = []
        self.failure = None
        self.packages = {}
        manifest = {'release': m.RELEASE}
        for label, version in (('before', '3.0.2-r3'), ('after', '3.0.2-r4')):
            parts = {'usr/bin/at-webserver': version.encode(), 'www/5700/logo.svg': b'common',
                     m.CONFIG[0]: b'default uci', m.CONFIG[1]: b'default client'}
            self.packages[label] = parts
            self.set_files(parts)
            pkg = payload / (label + '.ipk')
            pkg.write_bytes(packed({'data.tar.gz': packed(parts)}))
            script = ('print("' + label + '")\n').encode()
            manifest[label] = {'version': version, 'package': pkg.name, 'package_sha256': m.digest(pkg),
                               'helper_sha256': m.hashlib.sha256(script).hexdigest(),
                               'files': {'usr/bin/at-webserver': m.digest(self.root / 'usr/bin/at-webserver')}}
            if label == 'before':
                self.set_files({m.HELPER: script})
            else:
                (payload / 'cell-preference').write_bytes(script)
        self.set_files(self.packages['before'])
        self.set_files({m.CONFIG[0]: b'personal uci', m.CONFIG[1]: b'personal client'})
        (payload / 'manifest.json').write_text(json.dumps(manifest))
        self.upgrade = m.Upgrade(self.root, payload, self.call)

    def set_files(self, parts):
        for name, body in parts.items():
            path = self.root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(body)

    def call(self, args):
        if args[0] == 'pidof':
            if self.running:
                return '123'
            raise subprocess.CalledProcessError(1, args)
        if args[0].endswith('/etc/init.d/at-webserver'):
            self.running = args[1] != 'stop'
            return ''
        if args[:2] == ['opkg', 'status']:
            return 'Version: ' + ('3.0.2-r3' if self.version == 'before' else '3.0.2-r4') + '\n'
        self.assertIn('install', args)
        self.version = Path(args[-1]).stem
        self.installs.append(self.version)
        self.set_files(self.packages[self.version])
        if self.failure:
            error, self.failure = self.failure, None
            raise error
        return ''

    def test_apply_repeat_and_rollback_preserve_current_configuration(self):
        self.assertTrue(self.upgrade.action('apply')['changed'])
        self.assertFalse(self.upgrade.action('apply')['changed'])
        self.assertEqual((self.root / m.CONFIG[0]).read_bytes(), b'personal uci')
        self.set_files({m.CONFIG[1]: b'edited after upgrade'})
        self.assertTrue(self.upgrade.action('rollback')['changed'])
        self.assertFalse(self.upgrade.action('rollback')['changed'])
        self.assertEqual((self.root / m.CONFIG[1]).read_bytes(), b'edited after upgrade')
        self.assertEqual(self.installs, ['after', 'before'])

    def test_already_installed_or_partially_updated(self):
        self.version = 'after'
        self.set_files(self.packages['after'])
        self.running = False
        self.assertTrue(self.upgrade.action('apply')['changed'])
        self.assertTrue(self.upgrade.action('rollback')['changed'])
        self.assertEqual(self.installs, [])
        self.assertFalse(self.running)
        self.assertEqual(self.upgrade.action('check'), {'package': 'after', 'helper': 'before'})

    def test_modified_unrelated_package_file_defers_install(self):
        self.set_files({'www/5700/logo.svg': b'custom logo'})
        with self.assertRaisesRegex(ValueError, 'logo.svg'):
            self.upgrade.action('apply')
        self.assertEqual(self.installs, [])

    def test_install_failure_and_interrupted_retry(self):
        self.failure = RuntimeError('opkg failure')
        with self.assertRaisesRegex(RuntimeError, 'opkg failure'):
            self.upgrade.action('apply')
        self.assertEqual(self.upgrade.state(), {'package': 'before', 'helper': 'before'})
        self.failure = KeyboardInterrupt()
        with self.assertRaises(KeyboardInterrupt):
            self.upgrade.action('apply')
        self.assertEqual(self.upgrade.action('check'), {'pending': True})
        self.assertTrue(self.upgrade.action('apply')['changed'])
        self.assertFalse(self.upgrade.pending.exists())
        self.assertEqual((self.root / m.CONFIG[1]).read_bytes(), b'personal client')

    def test_active_scan_and_corrupt_payload_block_writes(self):
        session = self.root / 'overlay/at-webserver/scan-session.json'
        self.set_files({'overlay/at-webserver/scan-session.json': b'{}'})
        with self.assertRaisesRegex(RuntimeError, '蜂窝操作'):
            self.upgrade.action('apply')
        session.unlink()
        (self.upgrade.payload / 'cell-preference').write_text('invalid')
        with self.assertRaisesRegex(ValueError, 'SHA-256'):
            self.upgrade.action('apply')
        self.assertEqual(self.installs, [])


if __name__ == '__main__':
    unittest.main()
