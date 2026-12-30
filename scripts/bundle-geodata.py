#!/usr/bin/env python3
"""Freeze all MetaCubeX Geo SRS files at one commit into the 526 layout; never fetch on the router.

Output directory (same shape as 526's panel/server/resources/geodata/):
  LICENSE
  SOURCE.txt
  geodata.tar.gz   all <tag>.srs at archive root, sorted, mode 0644, mtime 0
  manifest.json    schema 1: source/version/date/counts/files
"""
import argparse
import base64
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shutil
import tarfile
import tempfile
import urllib.request

REPO = 'MetaCubeX/meta-rules-dat'
API = f'https://api.github.com/repos/{REPO}'
SAFE = re.compile(r'^(geoip|geosite)-[A-Za-z0-9._!@-]+\.srs$')


def request(url):
    headers = {'User-Agent': 'Open-Box-geodata-builder'}
    if url.startswith('https://api.github.com/') and os.environ.get('GITHUB_TOKEN'):
        headers['Authorization'] = 'Bearer ' + os.environ['GITHUB_TOKEN']
    return urllib.request.urlopen(urllib.request.Request(url, headers=headers), timeout=90)


def get_json(url):
    with request(url) as response:
        return json.load(response)


def verify(directory):
    directory = Path(directory)
    manifest = json.loads((directory / 'manifest.json').read_text())
    assert manifest['schema'] == 1 and manifest['source'] == REPO
    assert (directory / 'LICENSE').is_file() and (directory / 'SOURCE.txt').is_file()
    assert re.fullmatch('[a-f0-9]{40}', manifest['version'])
    files = manifest['files']
    assert files and all(SAFE.fullmatch(name) and '..' not in name for name in files)
    # 目录里只该有这 4 个文件(526 布局:没有散 .srs,也没有 sources.tar.gz)
    assert sorted(p.name for p in directory.iterdir()) == ['LICENSE', 'SOURCE.txt', 'geodata.tar.gz', 'manifest.json'], \
        'unexpected files in geodata dir'
    seen = {}
    with tarfile.open(directory / 'geodata.tar.gz', 'r:gz') as archive:
        for member in archive:
            assert member.isfile() and member.name in files, f'unexpected member: {member.name}'
            data = archive.extractfile(member).read()
            assert data[:3] == b'SRS' and len(data) > 4, f'invalid SRS: {member.name}'
            assert hashlib.sha256(data).hexdigest() == files[member.name], f'hash mismatch: {member.name}'
            seen[member.name] = True
    assert set(seen) == set(files), 'incomplete Geo snapshot'
    for kind in ('geoip', 'geosite'):
        assert manifest['counts'][kind] == sum(n.startswith(kind + '-') for n in files) > 0
    return manifest


def build(destination, ref='sing'):
    commit = get_json(f'{API}/commits/{ref}')
    version = commit['sha']
    root = get_json(f'{API}/git/trees/{version}')
    geo = next(entry for entry in root['tree'] if entry['path'] == 'geo')
    # The repository-wide recursive tree is truncated (many ASN files). Query Geo alone.
    tree = get_json(f"{API}/git/trees/{geo['sha']}?recursive=1")
    assert not tree.get('truncated'), 'truncated Geo tree'
    blobs = {entry['path']: entry for entry in tree['tree']
             if entry['type'] == 'blob' and re.fullmatch(r'(geoip|geosite)/[^/]+\.(srs|json)', entry['path'])}
    assert all(any(n.startswith(k + '/') for n in blobs) for k in ('geoip', 'geosite'))
    destination = Path(destination).resolve()
    destination.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='.geodata-', dir=destination.parent) as temp:
        stage = Path(temp)
        srcdir = stage / 'srs'
        srcdir.mkdir()
        files = {}
        source_count = 0
        license_data = base64.b64decode(get_json(f'{API}/license')['content'])
        (stage / 'LICENSE').write_bytes(license_data)
        # Stream the archive; only selected regular files are written, never extract upstream paths.
        with request(f'https://codeload.github.com/{REPO}/tar.gz/{version}') as response:
            with tarfile.open(fileobj=response, mode='r|gz') as archive:
                prefix = f'meta-rules-dat-{version}/geo/'
                for entry in archive:
                    if not entry.name.startswith(prefix):
                        continue
                    relative = entry.name[len(prefix):]
                    if relative not in blobs:
                        continue
                    expected = blobs[relative]
                    assert entry.isfile() and entry.size == expected['size'] < 16 * 1024 * 1024
                    data = archive.extractfile(entry).read()
                    git_hash = hashlib.sha1(f'blob {len(data)}\0'.encode() + data).hexdigest()
                    assert git_hash == expected['sha'], f'upstream hash mismatch: {relative}'
                    if relative.endswith('.json'):
                        source_count += 1
                        continue
                    name = relative.replace('/', '-')
                    assert SAFE.fullmatch(name) and '..' not in name and name not in files
                    (srcdir / name).write_bytes(data)
                    files[name] = hashlib.sha256(data).hexdigest()
        assert len(files) == source_count and len(files) + source_count == len(blobs), 'archive missing Geo files'
        manifest = {
            'schema': 1, 'source': REPO, 'version': version,
            'date': commit['commit']['committer']['date'],
            'counts': {k: sum(n.startswith(k + '-') for n in files) for k in ('geoip', 'geosite')},
            'files': dict(sorted(files.items())),
        }
        (stage / 'manifest.json').write_text(json.dumps(manifest, indent=2) + '\n')
        (stage / 'SOURCE.txt').write_text(f'https://github.com/{REPO}/tree/{version}/geo\n'
                                         'Compiled rule sets distributed unchanged from MetaCubeX.\n'
                                         'See LICENSE.\n')
        # 526 的 geodata.tar.gz:成员在归档根、按名排序、mode 0644、uid/gid 0、uname root、mtime 0。
        with open(stage / 'geodata.tar.gz', 'wb') as raw:
            with gzip.GzipFile(filename='', mode='wb', fileobj=raw, compresslevel=9, mtime=0) as gz:
                with tarfile.open(fileobj=gz, mode='w', format=tarfile.GNU_FORMAT) as tar:
                    for name in sorted(files):
                        data = (srcdir / name).read_bytes()
                        info = tarfile.TarInfo(name)
                        info.size = len(data)
                        info.mode = 0o644
                        info.uid = 0
                        info.gid = 0
                        info.uname = 'root'
                        info.gname = 'root'
                        info.mtime = 0
                        tar.addfile(info, io.BytesIO(data))
        shutil.rmtree(srcdir)
        verify(stage)
        if destination.exists():
            shutil.rmtree(destination)
        stage.rename(destination)
    print(json.dumps({k: manifest[k] for k in ('source', 'version', 'date', 'counts')}))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('directory')
    parser.add_argument('--ref', default='sing')
    parser.add_argument('--verify', action='store_true')
    args = parser.parse_args()
    if args.verify:
        result = verify(args.directory)
        print(f"Verified {len(result['files'])} Geo rule sets: {result['version']}")
    else:
        build(args.directory, args.ref)
