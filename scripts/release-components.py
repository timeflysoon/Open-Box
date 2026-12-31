#!/usr/bin/env python3
"""Build separately downloadable update components (schema 2) from a verified install tree.

Usage: python3 scripts/release-components.py <stage dir> <output dir>

产出(与上游 526 的清单字段一致,只是 size 写成字符串):
  open-box-<版本>-linux-<arch>-{app,kernel,kernel-mihomo,geo}.tar.gz(+ .sha256)
  open-box-<版本>-linux-<arch>-components.json(+ .sha256)   schema:2
  open-box-linux-<arch>-components.json(+ .sha256)          稳定别名(给 releases/latest/download)

size 写成字符串是有意的(方案 A):旧版(v1.1.501–581,只有 plan 没有 verify)的
component-update plan 把 size 当 int64 解析,遇到字符串会解析失败 rc=1 → update.sh
`component-update plan ... || return 1` → 静默退回整包升级;新版解析器两种都收。
不要改成数字。
"""
import hashlib
import json
from pathlib import Path
import sys
import tarfile


def sha(path):
    digest = hashlib.sha256()
    with Path(path).open('rb') as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b''):
            digest.update(block)
    return digest.hexdigest()


def build(stage, output):
    stage, output = Path(stage).resolve(), Path(output).resolve()
    meta = json.loads((stage / 'meta.json').read_text())
    geo_dir = 'panel/server/resources/geodata'
    geo = json.loads((stage / geo_dir / 'manifest.json').read_text())
    version, arch = meta['version'], meta['arch']
    prefix = f'open-box-{version}-linux-{arch}'

    all_rel = sorted(p.relative_to(stage).as_posix() for p in stage.rglob('*') if p.is_file())

    def group(rel):
        if rel.startswith('bin/sing-box'):
            return 'kernel'
        if rel.startswith('bin/mihomo'):
            return 'kernel-mihomo'
        if rel.startswith(geo_dir + '/'):
            return 'geo'
        return 'app'

    names = ['app', 'kernel', 'kernel-mihomo', 'geo']
    rels = {n: [r for r in all_rel if group(r) == n] for n in names}
    manifest = {'schema': 2, 'version': version, 'arch': arch, 'components': {}}

    for kind in names:
        name = f'{prefix}-{kind}.tar.gz'
        target = output / name
        with tarfile.open(target, 'w:gz', format=tarfile.GNU_FORMAT) as archive:
            for rel in rels[kind]:
                full = stage / rel
                info = archive.gettarinfo(str(full), arcname=rel)
                info.uid = info.gid = 0
                info.uname = info.gname = 'root'
                info.mode = 0o755 if (rel.startswith('bin/') or rel.endswith('.sh')) else 0o644
                with full.open('rb') as fh:
                    archive.addfile(info, fh)
        ref = {'version': version, 'asset': name, 'sha256': sha(target), 'size': str(target.stat().st_size)}
        if kind == 'app':
            ref['files'] = {'bin/openbox-panel': sha(stage / 'bin/openbox-panel')}
        elif kind == 'kernel':
            ref['version'] = meta['singboxVersion']
            ref['files'] = {'bin/sing-box': sha(stage / 'bin/sing-box')}
        elif kind == 'kernel-mihomo':
            ref['version'] = meta['mihomoVersion']
            ref['files'] = {'bin/mihomo': sha(stage / 'bin/mihomo')}
        else:
            ref['version'] = geo['version']
            ref['manifestSha256'] = sha(stage / geo_dir / 'manifest.json')
            ref['archiveSha256'] = sha(stage / geo_dir / 'geodata.tar.gz')
        manifest['components'][kind] = ref
        (output / (name + '.sha256')).write_text(f"{ref['sha256']}  {name}\n")

    name = f'{prefix}-components.json'
    (output / name).write_text(json.dumps(manifest, indent=2) + '\n')
    (output / (name + '.sha256')).write_text(f'{sha(output / name)}  {name}\n')
    # 稳定别名:release.latest/download 下取清单时用(update.sh 的 EXPECT_VERSION 为空时)
    stable = f'open-box-linux-{arch}-components.json'
    (output / stable).write_bytes((output / name).read_bytes())
    (output / (stable + '.sha256')).write_text(f'{sha(output / stable)}  {stable}\n')
    print(f'Components: {name}')


if __name__ == '__main__':
    build(*sys.argv[1:])
