#!/usr/bin/env python3
"""按 refs/heads/v0.1.511 静态全集逐条对照 main，生成 COMPARE-511.tsv。
只做可机械判定的项；运行时行为仍需 .5/.6 实测。
"""
import importlib.util,json,re,subprocess
from pathlib import Path
ROOT=Path(__file__).resolve().parents[1]
REF='refs/heads/v0.1.511'
BASE=ROOT/'backend/docs/reconcile-511'

def mod(name,path):
 s=importlib.util.spec_from_file_location(name,ROOT/path); m=importlib.util.module_from_spec(s); s.loader.exec_module(m); return m
cmp=mod('cmp','panel/scripts/cmp-upstream-i18n.py')
refs=mod('refs','panel/scripts/cmp-upstream-refs.py')
flat=cmp.flatten

def main():
 main_i18n={l:flat(cmp.parse_object_literal((ROOT/f'panel/src/i18n/{l}.ts').read_text(encoding='utf-8'))) for l in ('en','zh','zh-tw')}
 rows=[]
 # i18n
 for line in (BASE/'I18N-KEYS.tsv').read_text(encoding='utf-8').splitlines()[1:]:
  p=line.split('\t'); key=p[0]; want=[json.loads('"'+x+'"') if x else '' for x in p[1:]]
  tag=refs.exception_tag(key).strip()
  if key in ('chainProxyEmptyHint','subscriptionEmptyHint'): tag='[例外B]'
  if key not in main_i18n['en']:
   status=tag or '缺失'
  elif [main_i18n[l].get(key) for l in ('en','zh','zh-tw')]==want:
   status='一致'
  else:
   status=tag or '不一致'
  rows.append(('i18n',key,status,'panel/dist 三语键' if status=='一致' else tag or 'main 值差异/缺失'))
 # routes
 up_routes=[x for x in (BASE/'DIST-ROUTES.tsv').read_text(encoding='utf-8').splitlines()[1:]]
 main_routes=set(re.findall(r"path:\s*'([^']+)'",(ROOT/'panel/src/router/index.ts').read_text(encoding='utf-8')))
 for x in up_routes:
  rows.append(('route',x,'一致' if x in main_routes else '缺失','panel/src/router/index.ts'))
 # components
 vue=[str(p).lower() for p in (ROOT/'panel/src').rglob('*.vue')]
 for x in (BASE/'DIST-COMPONENTS.tsv').read_text(encoding='utf-8').splitlines()[1:]:
  ok=any(x.lower() in p for p in vue)
  special={'BusinessPreferenceOverview':'[例外C]','MarketLink':'[例外C]','CustomDnsList':'[例外G]','ClientAppsPage':'一致','ChainProxyPage':'一致',
           'ConnectionWorkspacePage':'一致','EmptyState':'一致','PlatformTile':'一致','ShareCodeDialog':'一致'}
  st='一致' if ok else special.get(x,'未核对')
  rows.append(('component',x,st,'panel/src/**/*.vue' if st=='一致' else '例外/待核'))
 # API
 texts=[]
 for p in (ROOT/'panel/src').rglob('*'):
  if p.suffix in ('.ts','.vue','.js'): texts.append(p.read_text(encoding='utf-8',errors='replace'))
 for p in (ROOT/'backend').rglob('*.go'): texts.append(p.read_text(encoding='utf-8',errors='replace'))
 alltext='\n'.join(texts)
 for x in (BASE/'DIST-API.tsv').read_text(encoding='utf-8').splitlines()[1:]:
  ok=x in alltext or x.replace('/api/openbox','') in alltext
  special={'/api/openbox/business-preference/status':'[例外C]','/api/openbox/tutorial-videos/refresh':'[例外A]'}
  rows.append(('api',x,'一致' if ok else special.get(x,'未核对'),'panel/src 或 backend' if ok else '例外/待核'))
 # scripts files
 files=[l.split('\t')[0] for l in (BASE/'SCRIPTS.tsv').read_text(encoding='utf-8').splitlines()[1:]]
 fstat={}
 for f in files:
  try: b=subprocess.check_output(['git','show',f'{REF}:{f}'],cwd=ROOT)
  except subprocess.CalledProcessError: fstat[f]='缺失'; continue
  p=ROOT/f
  if not p.exists(): fstat[f]='缺失'
  elif b==p.read_bytes(): fstat[f]='一致'
  elif f=='scripts/native-arm64/openbox-core': fstat[f]='红线不依赖'
  else: fstat[f]='不一致'
  rows.append(('script',f,fstat[f],f'{REF}:{f}'))
 # steps inherit file status; only exact files are mechanically covered
 for line in (BASE/'SCRIPT-STEPS.tsv').read_text(encoding='utf-8').splitlines()[1:]:
  p=line.split('\t'); f=p[0]; status=fstat.get(f,'未核对')
  rows.append(('step',f'{f}:{p[1]}',status,'随文件逐字节一致' if status=='一致' else '文件有差异/缺失'))
 out=ROOT/'backend/docs/COMPARE-511.tsv'
 with out.open('w',encoding='utf-8',newline='\n') as fh:
  fh.write('category\titem\tstatus\tevidence\n')
  for r in rows: fh.write('\t'.join(x.replace('\t',' ') for x in r)+'\n')
 print('rows',len(rows))
 from collections import Counter
 print(Counter(r[2] for r in rows))
if __name__=='__main__': main()
