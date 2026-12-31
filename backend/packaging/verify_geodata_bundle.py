#!/usr/bin/env python3
"""校验随包 geodata 为 526 布局:geodata.tar.gz 逐成员 sha256 与 manifest.json 一致,份数达标。

用法: python3 backend/packaging/verify_geodata_bundle.py [pkg/*.tar.gz]
"""
import glob
import hashlib
import io
import json
import sys
import tarfile


def main():
    arcs = sys.argv[1:] or sorted(glob.glob('pkg/*.tar.gz'))
    arc = arcs[0]
    with tarfile.open(arc, 'r:gz') as t:
        names = {m.name: m for m in t.getmembers() if m.isfile()}

        def pick(suffix):
            return next(v for k, v in names.items() if k == suffix or k.endswith('/' + suffix))

        mf = json.loads(t.extractfile(pick('panel/server/resources/geodata/manifest.json')).read())
        raw = t.extractfile(pick('panel/server/resources/geodata/geodata.tar.gz')).read()
    with tarfile.open(fileobj=io.BytesIO(raw), mode='r:gz') as g:
        files = {}
        for m in g:
            if not m.isfile():
                continue
            data = g.extractfile(m).read()
            files[m.name] = hashlib.sha256(data).hexdigest()
    assert set(files) == set(mf['files']), 'geodata.tar.gz 成员与 manifest.json 对不上'
    assert all(files[n] == mf['files'][n] for n in files), 'geodata 成员哈希与 manifest.json 对不上'
    site = sum(1 for n in files if n.startswith('geosite-'))
    ip = sum(1 for n in files if n.startswith('geoip-'))
    assert site == mf['counts']['geosite'] and ip == mf['counts']['geoip'], 'counts 对不上'
    assert site >= 1000 and ip >= 100, f'规则库分类太少(geosite={site} geoip={ip})'
    print(f'规则库已随包:geosite {site} 份 / geoip {ip} 份')


if __name__ == '__main__':
    main()
