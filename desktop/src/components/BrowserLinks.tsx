import { useEffect, useMemo, useRef, useState } from 'react';
import { Globe, Inbox, Search, Trash2 } from 'lucide-react';
import { useI18n } from '../lib/i18n';
import { listenMediaEvents, mediaRpc } from '../lib/ipc';
import type { LinkItem } from '../lib/linkBatch';
import { ModalDialog } from './ModalDialog';

interface Receiver { enabled: boolean; running: boolean; paired: boolean; chrome: boolean; edge: boolean }
interface IncomingLink { url: string; kind: LinkItem['kind']; title?: string }
interface Batch { id: string; links: IncomingLink[]; createdAt?: number }
interface MergedLink extends IncomingLink { host: string; batchCount: number }

function receiver<T>(action: string, id?: string, ids?: string[]) {
  return mediaRpc<T>('browserReceiver', { action, id, ids });
}

function safeHost(rawUrl: string): string {
  try {
    return new URL(rawUrl).hostname;
  } catch {
    return rawUrl;
  }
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
    <p className="text-[var(--text-secondary)]">{tr('配对轻量版 Chrome / Edge 扩展后，可一键发送当前页（快捷键 Alt+Shift+S）、右键链接或选中文本到 Sift 统一审核解析，零后台轮询。', 'Pair the lightweight Chrome / Edge extension to send the current page (Alt+Shift+S), right-clicked links, or selected URLs to Sift for unified review with zero background polling.')}</p>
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
  const [excluded, setExcluded] = useState<Set<string>>(() => new Set());
  const [query, setQuery] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const selectAllRef = useRef<HTMLInputElement | null>(null);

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

  // Merge all pending batches into a single deduplicated review queue while preserving arrival order.
  const merged = useMemo<MergedLink[]>(() => {
    const byUrl = new Map<string, MergedLink>();
    for (const batch of batches) {
      for (const item of batch.links || []) {
        const existing = byUrl.get(item.url);
        if (existing) {
          existing.batchCount += 1;
          if (!existing.title && item.title) existing.title = item.title;
        } else {
          byUrl.set(item.url, {
            url: item.url,
            kind: item.kind,
            title: item.title,
            host: safeHost(item.url),
            batchCount: 1,
          });
        }
      }
    }
    return [...byUrl.values()];
  }, [batches]);

  const visible = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return merged;
    return merged.filter(
      item =>
        item.url.toLowerCase().includes(q) ||
        item.host.toLowerCase().includes(q) ||
        (item.title || '').toLowerCase().includes(q),
    );
  }, [merged, query]);

  const picked = useMemo(() => merged.filter(item => !excluded.has(item.url)), [merged, excluded]);
  const visibleSelectedCount = useMemo(
    () => visible.filter(item => !excluded.has(item.url)).length,
    [visible, excluded],
  );
  const allVisibleSelected = visible.length > 0 && visibleSelectedCount === visible.length;
  const someVisibleSelected = visibleSelectedCount > 0 && visibleSelectedCount < visible.length;

  useEffect(() => {
    if (selectAllRef.current) {
      selectAllRef.current.indeterminate = someVisibleSelected;
    }
  }, [someVisibleSelected]);

  if (!merged.length) return null;

  const directTotal = merged.filter(item => item.kind === 'direct').length;
  const nonDirectTotal = merged.length - directTotal;
  const directPicked = picked.filter(item => item.kind === 'direct').length;

  const toggleOne = (url: string, checked: boolean) => {
    setExcluded(prev => {
      const next = new Set(prev);
      if (checked) next.delete(url);
      else next.add(url);
      return next;
    });
  };

  const toggleVisibleAll = (checked: boolean) => {
    setExcluded(prev => {
      const next = new Set(prev);
      for (const item of visible) {
        if (checked) next.delete(item.url);
        else next.add(item.url);
      }
      return next;
    });
  };

  const selectByKind = (wantDirect: boolean) => {
    setExcluded(() => {
      const next = new Set<string>();
      for (const item of merged) {
        const match = wantDirect ? item.kind === 'direct' : item.kind !== 'direct';
        if (!match) next.add(item.url);
      }
      return next;
    });
  };

  async function finish(accept: boolean) {
    if (busy) return;
    setBusy(true);
    setError('');
    // Snapshot only the batches currently shown to the user so any brand-new links
    // arriving while reviewing are never accidentally discarded.
    const reviewedIds = batches.map(b => b.id);
    const chosen = accept ? [...picked] : [];
    try {
      const removed = await receiver<number>('removeMany', '', reviewedIds);
      const idSet = new Set(reviewedIds);
      setBatches(items => items.filter(item => !idSet.has(item.id)));
      setExcluded(new Set());
      setQuery('');
      setOpen(false);
      if (accept && removed > 0 && chosen.length > 0) {
        onSubmit(chosen.map(({ kind, url }) => ({ kind, url, id: kind + ':' + url, status: 'queued' })));
      }
    } catch (err) {
      setError(String(err));
    } finally {
      setBusy(false);
    }
  }

  return <>
    <button type="button" onClick={() => setOpen(true)}
      className="relative z-20 mx-auto flex shrink-0 items-center gap-2 rounded-xl bg-[var(--accent-soft)] px-4 py-2 text-[0.8125rem] font-medium text-[var(--accent)] transition-colors hover:brightness-95">
      <Inbox size={16} />
      {tr(
        `浏览器发来 ${merged.length} 条链接${batches.length > 1 ? `（${batches.length} 次发送）` : ''} · 统一审核`,
        `${merged.length} link${merged.length === 1 ? '' : 's'} from browser${batches.length > 1 ? ` (${batches.length} sends)` : ''} · Review`,
      )}
    </button>
    {open && <ModalDialog open onClose={() => setOpen(false)} dismissDisabled={busy} widthClass="w-[min(94vw,640px)]"
      title={tr(`浏览器待审核队列（${merged.length} 条）`, `Browser review queue (${merged.length})`)}
      subtitle={tr(
        `已合并 ${batches.length} 次发送 · 支持全选与多选 · 未勾选的链接将被忽略`,
        `${batches.length} send${batches.length === 1 ? '' : 's'} merged · Select all or pick links · Unchecked links will be discarded`,
      )}
      footer={<>
        <button type="button" disabled={busy} onClick={() => finish(false)}
          className="inline-flex items-center gap-1.5 rounded-xl bg-[var(--bg-subtle)] px-3 py-2 text-xs font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-subtle-hover)] disabled:opacity-40">
          <Trash2 size={13} />{tr('全部忽略', 'Discard all')}
        </button>
        <button type="button" disabled={busy || !picked.length} onClick={() => finish(true)}
          className="rounded-xl bg-[var(--accent)] px-3.5 py-2 text-xs font-semibold text-[var(--on-accent)] hover:brightness-105 disabled:opacity-45">
          {directPicked
            ? tr(`确认并解析 ${picked.length} 条（含 ${directPicked} 条直链直接下载）`, `Confirm ${picked.length} (${directPicked} direct download${directPicked === 1 ? '' : 's'})`)
            : tr(`确认并解析已选 (${picked.length})`, `Confirm selected (${picked.length})`)}
        </button>
      </>}>
      <div className="space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl bg-[var(--bg-subtle)] px-3 py-2 text-xs">
          <label className="inline-flex cursor-pointer items-center gap-2 font-medium text-[var(--text-primary)]">
            <input
              ref={selectAllRef}
              type="checkbox"
              className="accent-[var(--accent)]"
              checked={allVisibleSelected}
              disabled={busy || !visible.length}
              onChange={e => toggleVisibleAll(e.target.checked)}
            />
            {allVisibleSelected ? tr('取消全选', 'Deselect all') : tr('全选', 'Select all')}
            <span className="text-[var(--text-muted)]">
              {tr(`已选 ${picked.length} / ${merged.length}`, `${picked.length} / ${merged.length} selected`)}
            </span>
          </label>
          <div className="flex flex-wrap items-center gap-1.5">
            {directTotal > 0 && nonDirectTotal > 0 && <>
              <button type="button" disabled={busy} onClick={() => selectByKind(false)}
                className="rounded-lg bg-[var(--bg-surface-solid)] px-2 py-1 text-[11px] font-medium text-[var(--text-secondary)] hover:text-[var(--accent)]">
                {tr(`仅选网页 (${nonDirectTotal})`, `Pages only (${nonDirectTotal})`)}
              </button>
              <button type="button" disabled={busy} onClick={() => selectByKind(true)}
                className="rounded-lg bg-[var(--bg-surface-solid)] px-2 py-1 text-[11px] font-medium text-[var(--text-secondary)] hover:text-[var(--accent)]">
                {tr(`仅选直链 (${directTotal})`, `Direct only (${directTotal})`)}
              </button>
            </>}
            <button type="button" disabled={busy} onClick={() => toggleVisibleAll(!allVisibleSelected)}
              className="rounded-lg px-2 py-1 text-[11px] font-medium text-[var(--accent)] hover:bg-[var(--bg-subtle-hover)]">
              {allVisibleSelected ? tr('清空勾选', 'Clear') : tr('全选当前', 'Select all')}
            </button>
          </div>
        </div>

        {merged.length > 6 && (
          <label className="flex items-center gap-2 rounded-xl bg-[var(--bg-subtle)] px-3 py-2 text-xs">
            <Search size={14} className="text-[var(--text-muted)]" />
            <input
              type="search"
              value={query}
              onChange={e => setQuery(e.target.value)}
              placeholder={tr('按标题、域名或链接筛选…', 'Filter by title, host or URL…')}
              className="min-w-0 flex-1 bg-transparent text-xs text-[var(--text-primary)] outline-none"
            />
          </label>
        )}

        <div className="sift-scroll max-h-[46vh] space-y-1 overflow-y-auto pr-1">
          {!visible.length && (
            <p className="py-6 text-center text-xs text-[var(--text-muted)]">
              {tr('没有匹配的链接', 'No matching links')}
            </p>
          )}
          {visible.map(item => {
            const checked = !excluded.has(item.url);
            return (
              <label key={item.url}
                className="flex cursor-pointer items-start gap-3 rounded-xl px-3 py-2 text-sm transition-colors hover:bg-[var(--bg-subtle)]"
                style={{ background: checked ? 'var(--bg-subtle)' : 'transparent' }}>
                <input
                  type="checkbox"
                  className="mt-1 accent-[var(--accent)]"
                  checked={checked}
                  disabled={busy}
                  onChange={e => toggleOne(item.url, e.target.checked)}
                />
                <span className="min-w-0 flex-1 space-y-0.5">
                  <span className="flex flex-wrap items-center gap-1.5">
                    <span className="rounded-md bg-[var(--bg-surface-solid)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--text-secondary)]">
                      {item.host}
                    </span>
                    {item.kind === 'direct' && (
                      <span className="rounded-md bg-[var(--accent-soft)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--accent)]">
                        {tr('直链', 'Direct')}
                      </span>
                    )}
                    {item.kind === 'share' && (
                      <span className="rounded-md bg-[var(--accent-soft)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--accent)]">
                        {tr('网盘', 'Cloud')}
                      </span>
                    )}
                  </span>
                  {item.title && (
                    <span className="block truncate text-[0.8125rem] font-medium text-[var(--text-primary)]" title={item.title}>
                      {item.title}
                    </span>
                  )}
                  <span className="block max-h-16 overflow-y-auto break-all text-xs text-[var(--text-secondary)]" title={item.url}>
                    {item.url}
                  </span>
                </span>
              </label>
            );
          })}
        </div>
        {error && <p role="alert" className="text-xs text-[var(--danger)]">{error}</p>}
      </div>
    </ModalDialog>}
  </>;
}
