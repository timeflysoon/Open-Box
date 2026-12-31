#!/usr/bin/env python3
"""Stage the shared compiler beside the patched kernel (no generated JS)."""
from pathlib import Path
import shutil,sys,subprocess
root=Path(__file__).resolve().parents[2]
dest=Path.cwd()/'third_party/openbox-engine'
if dest.exists():shutil.rmtree(dest)
shutil.copytree(root/'core/engine',dest,ignore=shutil.ignore_patterns('*_test.go','cmd'))
subprocess.run([sys.argv[1],'mod','edit','-require=openbox/engine@v0.0.0','-require=gopkg.in/yaml.v3@v3.0.1','-replace=openbox/engine=./third_party/openbox-engine'],check=True)
go_sum=Path.cwd()/'go.sum'
existing=set(go_sum.read_text().splitlines()) if go_sum.exists() else set()
extra=[line for line in (root/'core/engine/go.sum').read_text().splitlines() if line.startswith(('gopkg.in/yaml.v3 ','gopkg.in/check.v1 ')) and line not in existing]
if extra:
  with go_sum.open('a') as f:
    f.write('\n'.join(extra)+'\n')
subprocess.run([sys.argv[1],'mod','download','gopkg.in/yaml.v3@v3.0.1'],check=True)
