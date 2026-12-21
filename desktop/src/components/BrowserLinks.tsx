import { useEffect, useState } from 'react';
import { Globe, Inbox } from 'lucide-react';
import { useI18n } from '../lib/i18n';
import { listenMediaEvents, mediaRpc } from '../lib/ipc';
import type { LinkItem } from '../lib/linkBatch';
import { ModalDialog } from './ModalDialog';

interface Receiver { enabled: boolean; running: boolean; paired: boolean; chrome: boolean; edge: boolean }
interface Batch { id: string; links: Pick<LinkItem, 'url' | 'kind'>[] }

function receiver<T>(action: string, id?: string) {
  return mediaRpc<T>('browserReceiver', { action, id });
}

export function BrowserSettings() {
  const { tr } = useI18n();
  const [status, setStatus] = useState<Receiver>();
  const [code, setCode] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  async function change(action: string, id?: string) {
    setBusy(true);
    setError('');
    try {
      if (action === 'pair') setCode(await receiver<string>('pair'));
      else {
        setStatus(await receiver<Receiver>(action, id));
        setCode('');
      }
    } catch (err) { setError(String(err)); }
    finally { setBusy(false); }
  }
  useEffect(() => {
    void change('status');
    const pending = listenMediaEvents(ev => { if (ev.event === 'browserPaired') void change('status'); });
    return () => { void pending.then(stop => stop()); };
  }, []);
  useEffect(() => {
    if (!code) return;
    const timer = window.setTimeout(() => setCode(''), 120000);
    return () => window.clearTimeout(timer);
  }, [code]);

  return <section className="space-y-2 rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-subtle)] p-4 text-[0.78rem]">
    <div className="flex items-center gap-2">
      <Globe size={16} className="text-[var(--accent)]" />
      <strong className="flex-1 text-sm">{tr('浏览器扩展', 'Browser extension')}</strong>
      <button type="button" role="switch" aria-label={tr('接收浏览器链接', 'Receive browser links')} aria-checked={!!status?.enabled}
        disabled={busy} onClick={() => change(status?.enabled ? 'disable' : 'enable')}
        className="rounded-full bg-[var(--bg-subtle-hover)] px-3 py-1.5 aria-checked:bg-[var(--accent)] aria-checked:text-[var(--on-accent)]">
        {status?.running ? tr('接收已开启', 'Receiving') : status?.enabled ? tr('关闭接收', 'Disable receiver') : tr('开启接收', 'Enable receiver')}
      </button>
    </div>
    <p className="text-[var(--text-secondary)]">{tr('只接收本机 Chrome 和 Edge 发来的链接，确认后才处理。无需开启手机访问。', 'Receive from Chrome or Edge on this computer. Review before processing. Remote access is optional.')}</p>
    {status?.enabled && !status.running && <p role="alert">{tr('端口 17879 不可用，请关闭其他 Sift 实例后重试。', 'Port 17879 is busy. Close other Sift instances and retry.')}</p>}
    <div className="flex flex-wrap items-center gap-3">
      <span>{status?.paired ? tr('已配对', 'Paired') : tr('未配对', 'Not paired')}</span>
      {status?.running && <button type="button" className="text-[var(--accent)]" disabled={busy} onClick={() => change('pair')}>
        {tr('生成配对码', 'Create pairing code')}</button>}
      {(['chrome', 'edge'] as const).map(id => status?.[id] && <button key={id} type="button" className="text-[var(--danger)]" disabled={busy} onClick={() => change('revoke', id)}>
        {tr('撤销', 'Revoke')} {id === 'chrome' ? 'Chrome' : 'Edge'}</button>)}
      {status?.paired && !status.chrome && !status.edge && <button type="button" className="text-[var(--danger)]" disabled={busy} onClick={() => change('revoke')}>
        {tr('撤销配对', 'Revoke pairing')}</button>}
    </div>
    {code && <div className="space-y-1 rounded-xl bg-[var(--bg-surface-solid)] p-3">
      <output className="select-text font-mono text-xl tracking-widest">{code}</output>
      <p>{tr('在扩展中输入，2 分钟内有效。仅替换同一浏览器的配对。', 'Enter in the extension within 2 minutes. Only the pairing for this browser will be replaced.')}</p>
    </div>}
    {error && <p role="alert" className="text-[var(--danger)]">{error}</p>}
  </section>;
}

export function BrowserInbox({ onSubmit }: { onSubmit: (items: LinkItem[]) => void }) {
  const { tr } = useI18n();
  const [batches, setBatches] = useState<Batch[]>([]);
  const [open, setOpen] = useState(false);
  const [excluded, setExcluded] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    let version = 0;
    const refresh = async () => {
      const request = ++version;
      const items = await receiver<Batch[]>('inbox').catch(() => null);
      if (items && request === version) setBatches(items);
    };
    const sub = listenMediaEvents(ev => {
      if (ev.event === 'browserInboxChanged' || ev.event === 'ready') void refresh();
    });
    void sub.then(refresh);
    return () => { version++; void sub.then(stop => stop()); };
  }, []);

  const first = batches[0];
  if (!first) return null;
  const picked = first.links.filter(item => !excluded.includes(item.url));
  const direct = picked.filter(item => item.kind === 'direct').length;
  const count = batches.reduce((n, batch) => n + batch.links.length, 0);
  async function finish(accept: boolean) {
    if (busy) return;
    setBusy(true);
    setError('');
    try {
      const removed = await receiver<boolean>('remove', first.id);
      setBatches(items => items.filter(item => item.id !== first.id));
      setOpen(false);
      setExcluded([]);
      if (accept && removed) onSubmit(picked.map(({ kind, url }) => ({ kind, url, id: kind + ':' + url, status: 'queued' })));
    } catch (err) { setError(String(err)); }
    finally { setBusy(false); }
  }

  return <>
    <button type="button" onClick={() => setOpen(true)}
      className="relative z-20 mx-auto flex shrink-0 items-center gap-2 rounded-xl bg-[var(--accent-soft)] px-4 py-2 text-[0.8125rem] font-medium text-[var(--accent)]">
      <Inbox size={16} />{tr(`浏览器发来 ${count} 条链接 · 查看`, `${count} link${count === 1 ? '' : 's'} from browser · Review`)}
    </button>
    {open && <ModalDialog open onClose={() => setOpen(false)} dismissDisabled={busy}
      title={tr(`浏览器发来 ${first.links.length} 条链接`, `${first.links.length} link${first.links.length === 1 ? '' : 's'} from browser`)}
      subtitle={tr(`待处理 ${batches.length} 批 · 未选中的链接将被忽略`, `${batches.length} batch${batches.length === 1 ? '' : 'es'} pending · Unchecked links will be discarded`)}
      footer={<>
        <button type="button" disabled={busy} onClick={() => finish(false)}>{tr('取消本批', 'Discard batch')}</button>
        <button type="button" disabled={busy || !picked.length} onClick={() => finish(true)}
          className="rounded-xl bg-[var(--accent)] px-3 py-2 text-[var(--on-accent)] disabled:opacity-50">
          {direct ? tr(`确认 ${picked.length} 条 · ${direct} 条直链直接下载`, `Confirm ${picked.length} · ${direct} direct download${direct === 1 ? '' : 's'}`) : tr(`确认 ${picked.length} 条`, `Confirm ${picked.length}`)}
        </button>
      </>}>
      {first.links.map(item => <label key={item.url} className="flex cursor-pointer items-center gap-3 rounded-xl p-2 text-sm hover:bg-[var(--bg-subtle)]">
        <input type="checkbox" checked={!excluded.includes(item.url)} disabled={busy}
          onChange={e => setExcluded(e.target.checked ? excluded.filter(url => url !== item.url) : [...excluded, item.url])} />
        <span className="min-w-0 flex-1">
          <strong className="break-all">{new URL(item.url).hostname}</strong>
          <span className="block max-h-20 overflow-y-auto break-all text-xs text-[var(--text-secondary)]" title={item.url}>{item.url}</span>
        </span>
        {item.kind === 'direct' && <span className="text-xs text-[var(--accent)]">{tr('直链', 'Direct')}</span>}
      </label>)}
      {error && <p role="alert">{error}</p>}
    </ModalDialog>}
  </>;
}
