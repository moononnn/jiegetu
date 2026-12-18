"""Read-only check of this project's NSIS non-solid Deflate build. Does not run setup."""
from hashlib import sha256
import json
from pathlib import Path
import struct
import sys
import zlib


def check(condition, label):
    if not condition:
        raise ValueError(label)


def unpack(data):
    start = data.index(b'\xef\xbe\xad\xdeNullsoftInst') - 4
    size, total = struct.unpack_from('<II', data, start + 20)
    check(start + total == len(data), 'unexpected NSIS length')
    check(zlib.crc32(data[512:-4]) == struct.unpack_from('<I', data, len(data)-4)[0], 'NSIS CRC')
    pos = start + 28
    digests = set()
    header = None
    while pos < len(data)-4:
        code, = struct.unpack_from('<I', data, pos)
        pos += 4
        end = pos + (code & 0x7fffffff)
        check(end <= len(data)-4, 'truncated block')
        block = data[pos:end]
        if code >> 31:
            block = zlib.decompress(block, -15)
        if header is None:
            header = block
            check(len(header) == size, 'header size')
        else:
            digests.add(sha256(block).hexdigest())
        pos = end
    return header, digests


def verify(root, portable):
    setup, = root.glob('Jiegetu-*-Setup-x64.exe')
    header, digests = unpack(setup.read_bytes())
    manifest = (root / 'payload.json').read_bytes()
    digest = sha256(manifest).hexdigest()
    check(digest in digests and digest.encode('utf-16le') in header, 'manifest missing or wrong digest')
    check(sha256((root / 'verifysetup.exe').read_bytes()).hexdigest() in digests, 'verifier missing')
    rows = json.loads(manifest)
    names = {row['path'] for row in rows}
    expected = {p.relative_to(portable).as_posix() for p in portable.rglob('*') if p.is_file()}
    expected.difference_update({'使用说明.txt', 'README-试用.txt'})
    expected.add('jiegetu-go.installed')
    check(len(names) == len(rows) and names == expected, 'payload names differ from portable')
    for row in rows:
        name, digest = row['path'], row['sha256']
        check(digest in digests and Path(name).name.encode('utf-16le') in header, name)
        source = b'jiegetu-go-installed-v1\r\n' if name == 'jiegetu-go.installed' else (portable / name).read_bytes()
        check(sha256(source).hexdigest() == digest, name)
    print(f'PASS: CRC, manifest, verifier and {len(rows)} payload hashes. Runtime paths not exercised.')


if __name__ == '__main__':
    verify(Path(sys.argv[1]), Path(sys.argv[2]))
