import { useEffect, useMemo, useRef, useState } from 'react';
import { ArrowLeft, Bookmark, CheckCircle2, ChevronRight, Download, Folder, ListVideo, Loader2, RefreshCw, Search, X } from 'lucide-react';
import type { BiliAccount, CollectionEntry, CollectionSource, SiteLoginItem } from '../types';
import { useI18n } from '../lib/i18n';
import { formatRelativeTime } from '../lib/format';
import { isWebRemote, listenMediaEvents, mediaRpc, pickDirectory } from '../lib/ipc';
import { errorMessage } from '../lib/linkBatch';
import { ModalDialog } from './ModalDialog';

import { platforms } from '../lib/savedBrowser';

type Preview = {
  site: string;
  via?: string;
  method?: 'api' | 'browser' | 'extension' | string;
  cached?: boolean;
  syncedAt?: number;
  unverified?: boolean;
  previewId: string;
  sources: CollectionSource[];
  activeSource: string;
  title: string;
  entries: CollectionEntry[];
  partial: boolean;
};
type CacheSummary = {
  site: string;
  status: 'idle' | 'syncing' | 'ready' | 'error' | 'logged_out' | 'expired' | string;
  method?: string;
  syncedAt?: number;
  attemptAt?: number;
  error?: string;
  folderCount: number;
  itemCount: number;
  newCount?: number;
  hasCache: boolean;
  sources?: CollectionSource[];
};
type GlobalHit = {
  site: string;
  sourceKey?: string;
  sourceLabel?: string;
  id: string;
  title: string;
  uploader?: string;
  url: string;
  isNew?: boolean;
  syncedAt?: number;
};
type Rule = {
  id: string;
  site: string;
  title: string;
  dir: string;
  auto: boolean;
  running: boolean;
  last: number;
  total: number;
  queued: number;
  failed: number;
  skipped: number;
  completed: number;
  message: string;
};
type Props = {
  bili: BiliAccount;
  sites: SiteLoginItem[];
  defaultDir: string;
  browserAvailable?: boolean;
  resumeSite?: { site: string; seq: number } | null;
  onAccountsRefresh?: () => void;
  onClose: () => void;
  onLogin: (site: string, reason?: string) => void;
  onImport: (urls: string[]) => void;
};

const button = 'inline-flex items-center justify-center gap-1.5 rounded-lg bg-[var(--bg-subtle)] px-3 py-1.5 text-xs font-medium hover:bg-[var(--bg-subtle-hover)] disabled:opacity-40';
const primary = 'inline-flex items-center justify-center gap-1.5 rounded-lg bg-[var(--accent)] px-3 py-1.5 text-xs font-medium text-[var(--on-accent)] hover:brightness-105 disabled:opacity-40';
const quiet = 'text-xs text-[var(--text-muted)]';
const panel = 'rounded-xl bg-[var(--bg-subtle)] p-3';

function isAuthRequiredMessage(msg: string): boolean {
  return /未登录|登录已过期|登录状态已过期|请先在账号中心|重新登录|重新扫码|请登录后重试|sign\s*in|login\s*required|session\s*expired/i.test(msg);
}

export default function FavoritesModal({ bili, sites, defaultDir, browserAvailable = false, resumeSite = null, onAccountsRefresh, onClose, onLogin, onImport }: Props) {
  const { lang, tr, tPlatform } = useI18n();
  const [playlist, setPlaylist] = useState('');
  const [inlineLogin, setInlineLogin] = useState<{ key: string; name: string; status?: string; hint?: string } | null>(null);
  const [inlineBusy, setInlineBusy] = useState(false);
  const [site, setSite] = useState('');
  const [page, setPage] = useState<Preview>();
  const [folders, setFolders] = useState<CollectionSource[]>([]);
  const [cacheList, setCacheList] = useState<CacheSummary[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [query, setQuery] = useState('');
  const [globalQuery, setGlobalQuery] = useState('');
  const [globalHits, setGlobalHits] = useState<GlobalHit[]>([]);
  const [globalSearching, setGlobalSearching] = useState(false);
  const [globalSelected, setGlobalSelected] = useState(new Set<string>());
  const [selected, setSelected] = useState(new Set<string>());
  const [limit, setLimit] = useState(150);
  const [mode, setMode] = useState<'browse' | 'setup' | 'rules'>('browse');
  const [dir, setDir] = useState('');
  const [auto, setAuto] = useState(false);
  const [rules, setRules] = useState<Rule[]>([]);
  const [busy, setBusy] = useState(false);
  const [removing, setRemoving] = useState('');
  const request = useRef(0);
  const loginPoll = useRef<number | null>(null);
  const loginSeq = useRef(0);
  const running = rules.some(r => r.running);
  const name = (s: string) => tPlatform(platforms[s] || s);
  const sourceName = (s: string) => s === 'youtube.com' ? tr('播放列表', 'Playlists')
    : s === 'x.com' ? tr('书签', 'Bookmarks') : tr('收藏', 'Saved');
  const siteInfo = (s: string) => sites.find(v => v.key === s);
  const localExpired = (s: string) => s === 'bilibili.com' ? !!bili.expired : !!siteInfo(s)?.loggedIn && !!siteInfo(s)?.expired;
  const independent = (s: string) => s === 'bilibili.com' ? (bili.loggedIn && !bili.expired) : (!!siteInfo(s)?.loggedIn && !siteInfo(s)?.expired);
  const lastResumeSeq = useRef(0);

  const stopInlineLogin = (cancelWindow = false) => {
    loginSeq.current++;
    if (loginPoll.current) {
      window.clearInterval(loginPoll.current);
      loginPoll.current = null;
    }
    if (cancelWindow) {
      void mediaRpc('siteLoginCancel').catch(() => {});
    }
    setInlineLogin(null);
  };

  useEffect(() => {
    let disposed = false;
    const loadCache = () => {
      void mediaRpc<CacheSummary[]>('favoriteCacheStatus')
        .then(data => {
          if (!disposed && Array.isArray(data)) setCacheList(data);
        })
        .catch(() => {});
    };
    loadCache();
    let unlisten: (() => void) | null = null;
    void listenMediaEvents(({ event, data }) => {
      if (disposed || event !== 'favoriteCacheUpdated') return;
      const sitesData = (data as { sites?: CacheSummary[] } | undefined)?.sites;
      if (Array.isArray(sitesData)) setCacheList(sitesData);
    }).then(fn => {
      if (disposed) fn();
      else unlisten = fn;
    }).catch(() => {});
    if (!isWebRemote()) {
      void mediaRpc('siteLoginVerify', {}, 25)
        .then(() => {
          if (!disposed) {
            onAccountsRefresh?.();
            loadCache();
          }
        })
        .catch(() => {});
    }
    return () => {
      disposed = true;
      unlisten?.();
    };
  }, []);

  const cacheBySite = useMemo(() => {
    const m: Record<string, CacheSummary> = {};
    for (const item of cacheList) m[item.site] = item;
    return m;
  }, [cacheList]);
  const anyCacheSyncing = cacheList.some(c => c.status === 'syncing');
  const anyCachedSites = cacheList.some(c => c.hasCache);

  useEffect(() => {
    const q = globalQuery.trim();
    if (!q || site || mode !== 'browse') {
      setGlobalHits([]);
      setGlobalSearching(false);
      return;
    }
    let canceled = false;
    setGlobalSearching(true);
    const timer = window.setTimeout(() => {
      void mediaRpc<GlobalHit[]>('favoriteCacheSearch', { query: q, limit: 120 })
        .then(hits => {
          if (canceled) return;
          const list = Array.isArray(hits) ? hits : [];
          setGlobalHits(list);
          setGlobalSelected(prev => {
            if (!prev.size) return prev;
            const urls = new Set(list.map(h => h.url));
            const next = new Set<string>();
            for (const u of prev) if (urls.has(u)) next.add(u);
            return next;
          });
        })
        .catch(() => {
          if (!canceled) setGlobalHits([]);
        })
        .finally(() => {
          if (!canceled) setGlobalSearching(false);
        });
    }, 140);
    return () => {
      canceled = true;
      window.clearTimeout(timer);
    };
  }, [globalQuery, site, mode, cacheList]);

  const toggleGlobal = (hits: GlobalHit[], checked: boolean) => {
    setGlobalSelected(prev => {
      const next = new Set(prev);
      for (const h of hits) checked ? next.add(h.url) : next.delete(h.url);
      return next;
    });
  };
  const globalAllSelected = !!globalHits.length && globalHits.every(h => globalSelected.has(h.url));

  const triggerCacheSync = (targetSite = '') => {
    void mediaRpc<CacheSummary[]>('favoriteCacheSync', { site: targetSite, force: true })
      .then(data => {
        if (Array.isArray(data)) setCacheList(data);
      })
      .catch(() => {});
  };

  useEffect(() => () => {
    request.current++;
    stopInlineLogin(false);
    void mediaRpc('favoriteClose').catch(() => {});
  }, []);

  useEffect(() => {
    if (busy) return;
    let disposed = false;
    const refresh = () => mediaRpc<Rule[]>('favoriteRules').then(data => {
      if (!disposed) setRules(data);
    }).catch(err => { if (!disposed) setError(errorMessage(err)); });
    void refresh();
    const timer = window.setInterval(refresh, running ? 1200 : 5000);
    return () => { disposed = true; window.clearInterval(timer); };
  }, [busy, running]);

  const read = async (platform: string, key = '', refresh = false) => {
    const ticket = ++request.current;
    setError('');
    setLoading(true);
    setSite(platform);
    setQuery('');
    setLimit(150);
    setSelected(new Set());
    if (refresh || site !== platform) setPage(undefined);
    if ((!key && !refresh) || site !== platform) setFolders([]);
    try {
      const result = await mediaRpc<Preview>('favoritePreview', { site: platform, key, separate: true, refresh }, platform === 'x.com' ? 225 : 165);
      if (ticket !== request.current) return;
      setPage(result);
      setFolders(prev => [...new Map([...prev, ...result.sources].map(s => [s.key, s])).values()]);
    } catch (err) {
      if (ticket !== request.current) return;
      const msg = errorMessage(err);
      setError(msg);
      if (isAuthRequiredMessage(msg)) {
        onAccountsRefresh?.();
        // Jump straight to Sift's account login screen so the user can click to sign in immediately
        // instead of stopping at a dead-end "please sign in" error.
        onLogin(platform, msg);
      }
    } finally {
      if (ticket === request.current) setLoading(false);
    }
  };

  useEffect(() => {
    if (!resumeSite || !resumeSite.site || resumeSite.seq <= lastResumeSeq.current) return;
    lastResumeSeq.current = resumeSite.seq;
    setMode('browse');
    void read(resumeSite.site, '');
  }, [resumeSite]);

  const startInlineLogin = async (s: string) => {
    if (s === 'bilibili.com') return onLogin(s);
    stopInlineLogin(false);
    setError('');
    setInlineBusy(true);
    const seq = ++loginSeq.current;
    try {
      const res = await mediaRpc<{ key: string; name: string }>('siteLoginOpen', { key: s });
      if (seq !== loginSeq.current) return;
      setInlineLogin({
        key: res.key,
        name: res.name,
        status: 'waiting',
        hint: tr('请在弹出的浏览器窗口完成登录，关闭窗口即可自动保存并进入收藏列表（也可直接点「已完成，保存会话」）', 'Sign in inside the browser window, then close it to save and load your saved items automatically (or click Save Session).'),
      });
      loginPoll.current = window.setInterval(async () => {
        try {
          const poll = await mediaRpc<{ status: string; hint?: string; message?: string }>('siteLoginPoll', { key: res.key }, 15);
          if (seq !== loginSeq.current) return;
          if (poll.status === 'success') {
            stopInlineLogin(false);
            onAccountsRefresh?.();
            void read(s, '');
          } else if (poll.status === 'canceled' || poll.status === 'idle') {
            stopInlineLogin(false);
          } else if (poll.status === 'error') {
            stopInlineLogin(false);
            setError(poll.message || tr('保存登录状态失败', 'Failed to save sign-in'));
          } else {
            setInlineLogin(cur => (cur ? { ...cur, status: poll.status, hint: poll.hint || cur.hint } : null));
          }
        } catch {
          // retry next tick while browser initializes
        }
      }, 1200);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setInlineBusy(false);
    }
  };

  const finishInlineLogin = async () => {
    if (!inlineLogin) return;
    const targetSite = inlineLogin.key;
    stopInlineLogin(false);
    setInlineBusy(true);
    setError('');
    try {
      await mediaRpc('siteLoginFinish', { key: targetSite });
      onAccountsRefresh?.();
      void read(targetSite, '');
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setInlineBusy(false);
    }
  };

  const selectPlatform = async (s: string) => {
    // Active Sift local persistent session: pure HTTP / silent headless, zero browser popup.
    if (independent(s)) return read(s, '');
    // Not signed in (or local session expired): jump directly to Sift's account login screen
    // with this platform focused so the user can click sign-in right away.
    const reason = localExpired(s)
      ? tr(`${name(s)} 登录已过期，请直接点击下方按钮重新登录`, `${name(s)} session expired — sign in again below`)
      : tr(`请先在 Sift 登录 ${name(s)} 账号以导入收藏`, `Sign in to ${name(s)} in Sift to import saved items`);
    onLogin(s, reason);
  };

  const act = async (action: string, params: Record<string, unknown>) => {
    setBusy(true);
    setError('');
    try {
      setRules(await mediaRpc<Rule[]>('favoriteAction', { action, ...params }));
      setRemoving('');
      setMode('rules');
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };
  const chooseDir = async () => {
    try {
      const picked = await pickDirectory(dir || defaultDir);
      if (picked) setDir(picked);
    } catch (err) { setError(errorMessage(err)); }
  };
  const back = () => {
    if (mode === 'browse') {
      request.current++;
      stopInlineLogin(true);
      void mediaRpc('favoriteClose').catch(() => {});
      setSite('');
      setFolders([]);
      setPage(undefined);
      setLoading(false);
    }
    setMode('browse');
    setRemoving('');
    setError('');
  };
  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return (page?.entries || []).filter(e => !q || (e.title + ' ' + e.uploader).toLowerCase().includes(q));
  }, [query, page]);
  const all = !!filtered.length && filtered.every(e => selected.has(e.url));
  const toggle = (entries: CollectionEntry[], checked: boolean) => {
    setSelected(prev => {
      const next = new Set(prev);
      for (const e of entries) checked ? next.add(e.url) : next.delete(e.url);
      return next;
    });
  };
  const currentSource = folders.find(f => f.key === page?.activeSource);
  const currentTitle = currentSource?.label || page?.title;
  const browsing = mode === 'browse';
  const details = browsing && page?.activeSource;
  const globalSearchActive = browsing && !site && globalQuery.trim().length > 0;
  return (
    <ModalDialog open onClose={onClose} widthClass="w-[min(94vw,660px)]"
      title={mode === 'rules' ? tr('收藏下载管理', 'Saved Downloads') : mode === 'setup' ? tr('收藏自动下载', 'Auto-Download Saved List') : tr('导入收藏', 'Import saved items')}
      subtitle={mode === 'rules' ? tr('仅在桌面端运行时自动检查新收藏并下载。移除规则会清除已下载记录，保留本地文件。', 'Checks for new saved items while desktop Sift is open. Removing a rule clears its download history and keeps local files.')
        : site ? name(site) + ' · ' + sourceName(site) : tr('打开 Sift 时会自动在后台静默同步各已登录平台的收藏夹链接到本地，点开即可秒级浏览。', 'Sift silently syncs saved lists from signed-in platforms in the background so opening them is instant.')}
      footer={details ? <>
        <button className={button} disabled={page?.unverified} onClick={() => { setMode('setup'); setAuto(false); setDir(''); setError(''); }}>
          <Download size={15} />{tr('自动下载整个列表', 'Auto-download list')}
        </button>
        <button className={primary} disabled={!selected.size} onClick={() => onImport([...selected])}>
          {tr('解析所选', 'Parse selected')} ({selected.size})
        </button>
      </> : globalSearchActive ? <>
        <button className={button} onClick={() => { setGlobalQuery(''); setGlobalSelected(new Set()); }}>
          {tr('清空搜索', 'Clear search')}
        </button>
        <button className={primary} disabled={!globalSelected.size} onClick={() => onImport([...globalSelected])}>
          {tr('解析所选', 'Parse selected')} ({globalSelected.size})
        </button>
      </> : mode === 'setup' ? <>
        <button className={button} disabled={busy} onClick={back}>{tr('取消', 'Cancel')}</button>
        <button className={primary} disabled={!dir || busy || running} onClick={() => act('create', { previewId: page?.previewId, dir, auto })}>
          {running ? tr('已有收藏下载在进行', 'Another saved download is running') : tr('保存并开始下载', 'Save & start')}
        </button>
      </> : undefined}>
      <div className="space-y-3 text-[0.8125rem] text-[var(--text-primary)]">
        {mode !== 'setup' && (
          <div className="flex flex-wrap items-center justify-between gap-2">
            {site || !browsing ?
              <button className={button} disabled={busy} onClick={back}><ArrowLeft size={14} />{tr('返回', 'Back')}</button>
              : (
                <div className="flex items-center gap-2">
                  <span className={quiet}>{tr('选择来源', 'Sources')}</span>
                  <button
                    className={button}
                    disabled={anyCacheSyncing}
                    onClick={() => triggerCacheSync('')}
                    title={tr('在后台重新同步所有已登录平台的收藏夹链接到本地', 'Refresh local saved-item cache for all signed-in platforms')}
                  >
                    <RefreshCw size={13} className={anyCacheSyncing ? 'animate-spin' : ''} />
                    {anyCacheSyncing ? tr('后台同步中…', 'Syncing…') : tr('同步全部收藏', 'Sync all')}
                  </button>
                </div>
              )}
            {browsing && <button className={button + ' text-[var(--accent)]'} onClick={() => { setError(''); setMode('rules'); }}>
              <Download size={15} />{tr('收藏下载管理', 'Saved Downloads')} ({rules.length}){running && <Loader2 className="animate-spin" size={13} />}
            </button>}
          </div>
        )}
        {error && <div role="alert" className={panel + ' break-words text-xs text-[var(--danger)]'}>{error}</div>}
        {browsing && inlineLogin && !site && <div className={panel + ' flex flex-wrap items-center justify-between gap-2'}>
          <div className="min-w-0 flex-1 space-y-0.5">
            <p className="flex items-center gap-1.5 font-medium">
              <Loader2 size={14} className="animate-spin text-[var(--accent)]" />
              {inlineLogin.status === 'settling'
                ? tr(`已检测到 ${inlineLogin.name} 登录，正在保存持久会话…`, `${inlineLogin.name} sign-in detected, saving…`)
                : tr(`正在等待 ${inlineLogin.name} 登录…`, `Waiting for ${inlineLogin.name} sign-in…`)}
            </p>
            <p className={quiet}>{inlineLogin.hint}</p>
          </div>
          <div className="flex items-center gap-1.5">
            <button className={primary} disabled={inlineBusy} onClick={finishInlineLogin}>{tr('已完成，保存会话', 'Save session')}</button>
            <button className={button} onClick={() => stopInlineLogin(true)}>{tr('取消', 'Cancel')}</button>
          </div>
        </div>}
        {browsing && !site && (anyCachedSites || globalQuery.trim().length > 0) && (
          <div className="space-y-2">
            <div className="flex items-center gap-2">
              <label className="flex min-w-0 flex-1 items-center gap-2 rounded-xl bg-[var(--bg-subtle)] px-3 py-2">
                <Search size={14} className="shrink-0 text-[var(--text-muted)]" />
                <input
                  type="search"
                  aria-label={tr('跨平台全局搜索已同步收藏', 'Search synced saved items across all platforms')}
                  className="min-w-0 flex-1 bg-transparent text-xs outline-none placeholder:text-[var(--text-muted)] [&::-webkit-search-cancel-button]:hidden"
                  placeholder={tr('跨平台搜索全部已同步收藏（标题、作者、收藏夹）…', 'Search synced saved items across all platforms…')}
                  value={globalQuery}
                  onChange={e => setGlobalQuery(e.target.value)}
                />
                {globalSearching && <Loader2 size={13} className="shrink-0 animate-spin text-[var(--accent)]" />}
                {globalQuery && (
                  <button
                    type="button"
                    aria-label={tr('清空全局搜索', 'Clear global search')}
                    onClick={() => { setGlobalQuery(''); setGlobalSelected(new Set()); }}
                    className="text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                  >
                    <X size={13} />
                  </button>
                )}
              </label>
              {globalSearchActive && (
                <button className={button} disabled={!globalHits.length} onClick={() => toggleGlobal(globalHits, !globalAllSelected)}>
                  {globalAllSelected ? tr('取消全选', 'Deselect all') : tr('全选', 'Select all')} ({globalHits.length})
                </button>
              )}
            </div>

            {globalSearchActive && (
              <div className="sift-scroll max-h-[42vh] overflow-auto rounded-xl bg-[var(--bg-subtle)] p-1.5">
                {!globalSearching && !globalHits.length ? (
                  <p className={quiet + ' py-8 text-center'}>{tr('在已同步的收藏中没有找到匹配项', 'No matching items found in synced saved lists')}</p>
                ) : (
                  globalHits.map(hit => (
                    <label key={`${hit.site}:${hit.id}`} className="flex cursor-pointer items-center gap-2 rounded-lg p-2 hover:bg-[var(--bg-subtle-hover)]">
                      <input
                        type="checkbox"
                        className="accent-[var(--accent)]"
                        checked={globalSelected.has(hit.url)}
                        onChange={ev => toggleGlobal([hit], ev.target.checked)}
                      />
                      <span
                        className="shrink-0 rounded-md px-1.5 py-0.5 text-[10px] font-medium"
                        style={{ background: 'var(--bg-surface-solid)', color: 'var(--text-secondary)' }}
                      >
                        {name(hit.site)}
                      </span>
                      {hit.isNew && (
                        <span
                          className="shrink-0 rounded-full px-1.5 py-0.2 text-[10px] font-semibold"
                          style={{ background: 'var(--success-soft)', color: 'var(--success)' }}
                        >
                          {tr('新', 'NEW')}
                        </span>
                      )}
                      <span title={hit.title} className="min-w-0 flex-1 truncate">{hit.title}</span>
                      {hit.sourceLabel && (
                        <span className={quiet + ' hidden max-w-28 truncate sm:inline'}>{hit.sourceLabel}</span>
                      )}
                      {hit.uploader && (
                        <span className={quiet + ' max-w-28 truncate'}>{hit.uploader}</span>
                      )}
                    </label>
                  ))
                )}
              </div>
            )}
          </div>
        )}
        {browsing && !site && !globalSearchActive && <div className="grid gap-2 sm:grid-cols-2">
          {Object.keys(platforms).sort((a, b) => Number(independent(b)) - Number(independent(a)) || Number(localExpired(b)) - Number(localExpired(a))).map(s => {
            const hasLocal = independent(s);
            const isExpired = localExpired(s) || cacheBySite[s]?.status === 'expired';
            const cache = cacheBySite[s];
            const syncing = cache?.status === 'syncing';
            const acctLabel = s === 'bilibili.com' ? bili.name : siteInfo(s)?.account;
            const Icon = s === 'youtube.com' ? ListVideo : s === 'x.com' ? Bookmark : Folder;
            let syncNote = '';
            let syncTone: 'muted' | 'success' | 'accent' | 'danger' = 'muted';
            if (syncing) {
              syncNote = tr('后台同步中…', 'Syncing in background…');
              syncTone = 'accent';
            } else if (isExpired) {
              syncNote = tr('登录已过期，请重新登录', 'Session expired — sign in again');
              syncTone = 'danger';
            } else if (hasLocal) {
              if (cache?.hasCache && cache.syncedAt) {
                const counts = [
                  cache.folderCount > 1 ? tr(`${cache.folderCount} 个列表`, `${cache.folderCount} lists`) : '',
                  cache.itemCount > 0 ? tr(`${cache.itemCount} 项`, `${cache.itemCount} items`) : '',
                  formatRelativeTime(cache.syncedAt, lang),
                ].filter(Boolean).join(' · ');
                syncNote = cache.status === 'error'
                  ? tr(`已缓存（${counts}）· 上次自动同步未完成`, `Cached (${counts}) · last sync incomplete`)
                  : tr(`已同步 · ${counts}`, `Synced · ${counts}`);
                syncTone = cache.status === 'error' ? 'muted' : 'success';
              } else if (cache?.status === 'error') {
                syncNote = tr('暂未同步（点击手动读取）', 'Not synced yet (click to load)');
                syncTone = 'muted';
              } else {
                syncNote = tr('等待后台同步…', 'Pending background sync…');
                syncTone = 'muted';
              }
            }
            const noteColor =
              syncTone === 'success'
                ? 'var(--success)'
                : syncTone === 'accent'
                  ? 'var(--accent)'
                  : syncTone === 'danger'
                    ? 'var(--danger)'
                    : 'var(--text-muted)';
            return <button key={s} disabled={inlineBusy} onClick={() => selectPlatform(s)}
              className={panel + ' flex items-center gap-3 text-left hover:bg-[var(--bg-subtle-hover)] disabled:opacity-50'}>
              <Icon size={17} className="shrink-0 text-[var(--accent)]" />
              <span className="min-w-0 flex-1 space-y-0.5">
                <span className="flex items-center gap-1.5 truncate font-medium">
                  <span className="truncate">{name(s)} <span className={quiet}>{sourceName(s)}</span></span>
                  {(hasLocal || isExpired) && acctLabel && (
                    <span className="truncate text-[11px] font-normal text-[var(--text-muted)]">· {acctLabel}</span>
                  )}
                  {hasLocal && !isExpired && !syncing && (cache?.newCount || 0) > 0 && (
                    <span
                      className="shrink-0 rounded-full px-1.5 py-0.2 text-[10px] font-semibold"
                      style={{ background: 'var(--success-soft)', color: 'var(--success)' }}
                    >
                      +{cache!.newCount} {tr('新', 'new')}
                    </span>
                  )}
                </span>
                {syncNote ? (
                  <span className="flex items-center gap-1 truncate text-[11px]" style={{ color: noteColor }}>
                    {syncing && <Loader2 size={11} className="shrink-0 animate-spin" />}
                    {!syncing && syncTone === 'success' && <CheckCircle2 size={11} className="shrink-0" />}
                    <span className="truncate">{syncNote}</span>
                  </span>
                ) : (
                  <span className="block truncate text-[11px] text-[var(--text-muted)]">{tr('未登录', 'Not signed in')}</span>
                )}
              </span>
              {hasLocal && !isExpired ? <ChevronRight size={15} className="shrink-0" /> : <span className="shrink-0 text-xs text-[var(--accent)]">{isExpired ? tr('重新登录', 'Relogin') : tr('去登录', 'Sign in')}</span>}
            </button>;
          })}
        </div>}
        {browsing && !globalSearchActive && (!site || site === 'youtube.com') && <form className="flex gap-2" onSubmit={e => {
          e.preventDefault();
          if (playlist.trim()) void read('youtube.com', playlist.trim());
        }}>
          <input value={playlist} onChange={e => setPlaylist(e.target.value)} disabled={loading}
            aria-label={tr('YouTube 播放列表链接或 ID', 'YouTube playlist URL or ID')}
            placeholder={tr('粘贴 YouTube 播放列表链接或 ID', 'Paste YouTube playlist URL or ID')}
            className="min-w-0 flex-1 rounded-xl bg-[var(--bg-subtle)] px-3 py-2 text-xs" />
          <button disabled={!playlist.trim() || loading} className={primary}>{tr('读取列表', 'Open playlist')}</button>
        </form>}
        {browsing && site && <>
          {page?.cached && page.syncedAt ? (
            <p className={quiet + ' flex items-center gap-1.5'}>
              <CheckCircle2 size={12} className="shrink-0 text-[var(--success)]" />
              {tr(
                `已加载本地同步记录（${formatRelativeTime(page.syncedAt, lang)}），点右侧「同步最新」可拉取最新收藏。`,
                `Loaded from local sync cache (${formatRelativeTime(page.syncedAt, lang)}). Click Sync latest to refresh.`,
              )}
            </p>
          ) : page?.via === 'separate' ? (
            <p className={quiet}>
              {page.method === 'api'
                ? tr('已同步最新收藏并保存到本地（通过持久会话接口直连，与下载共用登录态）。', 'Synced latest saved items locally via direct API (shared with downloads).')
                : tr('已同步最新收藏并保存到本地（后台持久会话读取，与下载共用登录态）。', 'Synced latest saved items locally via persistent session.')}
            </p>
          ) : null}
          {site === 'youtube.com' && page && !page.activeSource && !folders.length &&
            <p className={quiet}>{tr('当前频道没有可导入的播放列表。可切换频道或粘贴链接。已排除喜欢、稍后观看和自动混播。', 'No eligible playlists on this channel. Switch channels or paste a link. Likes, Watch Later and mixes are excluded.')}</p>}
          {error && (
            <div className="flex flex-wrap items-center gap-2">
              <button className={primary} onClick={() => onLogin(site, error)}>
                {tr(`前往账号中心登录 ${name(site)}`, `Sign in to ${name(site)}`)}
              </button>
              {site !== 'bilibili.com' && browserAvailable && !isWebRemote() && (
                <button className={button} onClick={() => { setSite(''); void startInlineLogin(site); }}>
                  {tr('直接打开登录窗口', 'Open sign-in window directly')}
                </button>
              )}
            </div>
          )}
          <div className="flex items-center gap-2">
            {!!folders.length && <select aria-label={sourceName(site)} className="min-w-0 flex-1 rounded-lg bg-[var(--bg-subtle)] p-2"
              value={page?.activeSource || ''} disabled={loading} onChange={e => read(site, e.target.value)}>
              <option disabled value="">{tr('选择列表', 'Choose a list')}</option>
              {folders.map(f => <option key={f.key} value={f.key}>{f.label}{f.count ? ' (' + f.count + ')' : ''}</option>)}
            </select>}
            <button className={button} disabled={loading} onClick={() => read(site, page?.activeSource, true)}><RefreshCw size={13} className={loading ? 'animate-spin' : ''} />{tr('同步最新', 'Sync latest')}</button>
            <button className={button} disabled={loading} onClick={() => onLogin(site)}>{tr('账号中心', 'Accounts')}</button>
          </div>
          {loading && <p role="status" className="flex items-center justify-center gap-2 py-12 text-[var(--text-muted)]">
            <Loader2 size={16} className="animate-spin" />{tr('正在读取，较大的列表可能需要几分钟…', 'Reading saved items. Large lists may take a few minutes…')}
          </p>}
          {page?.unverified && <p className={quiet}>{tr('暂时无法确认当前账号，可以手动导入。请在扩展中刷新账号后再设置同步。', 'Import is available. Refresh your browser profile before setting up sync.')}</p>}
          {page?.partial && <p className={quiet}>{tr('列表未能完整加载，当前仅显示已读取的内容。可稍后刷新。', 'This list is incomplete. Refresh to try again.')}</p>}
          {page && currentSource && currentSource.count > page.entries.length && (
            <p className={quiet}>{tr(
              `平台标注 ${currentSource.count} 项，本次可读取 ${page.entries.length} 项。导入和同步仅处理可读取的内容。`,
              `The platform lists ${currentSource.count} items. Only the ${page.entries.length} available items can be imported or synced.`,
            )}</p>
          )}
          {page && !page.activeSource && folders.map(f => (
            <button key={f.key} className={panel + ' flex w-full items-center gap-2 text-left hover:bg-[var(--bg-subtle-hover)]'} onClick={() => read(site, f.key)}>
              <Folder size={15} /><span className="flex-1 truncate">{f.label}</span>{f.count || ''}<ChevronRight size={14} />
            </button>
          ))}
          {details && <>
            <div className="flex items-center gap-2">
              <label className="flex min-w-0 flex-1 items-center gap-2 rounded-lg bg-[var(--bg-subtle)] px-3 py-2">
                <Search size={14} /><input type="search" className="min-w-0 flex-1 bg-transparent text-xs outline-none"
                  placeholder={tr('筛选标题或作者', 'Filter by title or author')} value={query} onChange={e => { setQuery(e.target.value); setLimit(150); }} />
              </label>
              <button className={button} disabled={!filtered.length} onClick={() => toggle(filtered, !all)}>
                {all ? tr('取消全选', 'Deselect all') : tr('全选', 'Select all')} ({filtered.length})
              </button>
            </div>
            <div className="sift-scroll max-h-[38vh] overflow-auto">
              {!filtered.length && <p className={quiet + ' py-6 text-center'}>{tr('没有符合条件的内容', 'No matching items')}</p>}
              {filtered.slice(0, limit).map(e => (
                <label key={e.id} className="flex cursor-pointer items-center gap-2 rounded-lg p-2 hover:bg-[var(--bg-subtle)]">
                  <input type="checkbox" className="accent-[var(--accent)]" checked={selected.has(e.url)} onChange={ev => toggle([e], ev.target.checked)} />
                  <span className={quiet}>{e.index + 1}</span>
                  {e.isNew && (
                    <span
                      className="shrink-0 rounded-full px-1.5 py-0.2 text-[10px] font-semibold"
                      style={{ background: 'var(--success-soft)', color: 'var(--success)' }}
                    >
                      {tr('新', 'NEW')}
                    </span>
                  )}
                  <span title={e.title} className="min-w-0 flex-1 truncate">{e.title}</span>
                  {e.uploader && <span className={quiet + ' max-w-32 truncate'}>{e.uploader}</span>}
                </label>
              ))}
              {filtered.length > limit && <button className={button} onClick={() => setLimit(n => n + 150)}>{tr('显示更多', 'Show more')}</button>}
            </div>
          </>}
        </>}
        {mode === 'setup' && page && <>
          <div className={panel + ' space-y-1'}>
            <p className="font-medium">{currentTitle} · {page.entries.length} {tr('项', 'items')}</p>
            <p className={quiet}>{tr('下载范围是已读取的整个列表，忽略勾选和筛选。已下载、已入队或目标目录已有同规格下载记录的内容会自动跳过。', 'Downloads all loaded items regardless of selection or filter. Already downloaded, queued, or matching local files are skipped.')}</p>
            <p className={quiet}>{tr('使用默认媒体选项，仅保存到本地。取消收藏不会删除本地文件。', 'Uses default media options and saves locally. Unsaving an item keeps its local files.')}</p>
          </div>
          <button className={panel + ' flex w-full items-center gap-2 text-left hover:bg-[var(--bg-subtle-hover)]'} onClick={chooseDir}>
            <Folder size={16} /><span className="min-w-0 flex-1 break-all">{dir || tr('选择本地保存文件夹', 'Choose a local folder')}</span><ChevronRight size={14} />
          </button>
          <label className="flex items-center gap-2"><input type="checkbox" checked={auto} onChange={e => setAuto(e.target.checked)} />
            {tr('Sift 运行时，每小时自动检查新收藏并下载', 'Check hourly for new saved items and download while Sift is open')}</label>
        </>}
        {mode === 'rules' && <>
          {!rules.length && <p className={quiet + ' py-8 text-center'}>{tr('选择一个收藏夹或播放列表，点击「自动下载整个列表」即可添加规则。', 'Open a saved folder or playlist and choose Auto-download list.')}</p>}
          {rules.map(r => <div key={r.id} className={panel + ' space-y-2'}>
            <p className="flex items-center gap-2 font-medium">{r.running && <Loader2 size={14} className="animate-spin" />}{name(r.site)} · {r.title}</p>
            <p className={quiet + ' break-all'}>{r.dir}</p>
            <p className={quiet}>
              {r.running ? tr('检查下载中', 'Checking & downloading') : r.last ? new Date(r.last * 1000).toLocaleString() : tr('等待检查', 'Pending')}
              {' · '}{tr(`共 ${r.total} 项，入队 ${r.queued}，跳过 ${r.skipped}，失败 ${r.failed}，累计完成 ${r.completed}`, `${r.total} items · ${r.queued} queued · ${r.skipped} skipped · ${r.failed} failed · ${r.completed} completed overall`)}
            </p>
            {r.message && <p className="break-words text-xs text-[var(--danger)]">{r.message}</p>}
            <div className="flex flex-wrap items-center gap-2">
              <label className="mr-auto flex items-center gap-2 text-xs">
                <input type="checkbox" checked={r.auto} disabled={busy || r.running} onChange={e => act('auto', { id: r.id, auto: e.target.checked })} />
                {tr('每小时检查下载', 'Check hourly')}
              </label>
              <button className={button + ' text-[var(--accent)]'} disabled={busy || (running && !r.running)} onClick={() => act(r.running ? 'stop' : 'run', { id: r.id })}>
                {r.running ? tr('停止下载', 'Stop') : tr('立即检查下载', 'Check now')}
              </button>
              {removing === r.id && <button className={button} onClick={() => setRemoving('')}>{tr('取消', 'Cancel')}</button>}
              <button className={button + ' text-[var(--danger)]'} disabled={busy || r.running} onClick={() => removing === r.id ? act('remove', { id: r.id }) : setRemoving(r.id)}>
                {removing === r.id ? tr('确认移除', 'Confirm removal') : tr('移除', 'Remove')}
              </button>
            </div>
          </div>)}
        </>}
      </div>
    </ModalDialog>
  );
}
