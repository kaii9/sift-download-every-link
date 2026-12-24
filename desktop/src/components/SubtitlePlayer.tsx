import { useEffect, useRef, useState } from 'react';
import { Play, Search, X } from 'lucide-react';
import { isTauri, mediaRpc, webFileMeta } from '../lib/ipc';
import { useI18n } from '../lib/i18n';
import type { HistoryRow, RemoteFileItem, RemoteFileMeta, SubtitleMatch } from '../types';
import { ModalDialog } from './ModalDialog';
import { SubtitleHits } from './SubtitleHits';

function matchingMedia(files: RemoteFileItem[], cue: SubtitleMatch) {
  const subtitle = cue.filepath?.replaceAll('\\', '/').toLowerCase() || '';
  const name = subtitle.split('/').pop() || '';
  const stem = (path: string) => path.toLowerCase().replace(/\.[^.]+$/, '');
  const matched = files.filter(f => name.startsWith(stem(f.name) + '.'));
  if (matched.length === 1) return matched[0];
  if (matched.length > 1) {
    const dir = subtitle.slice(0, -name.length);
    const sameDir = matched.filter(f => dir.endsWith('/' + f.rel.slice(0, -f.name.length).toLowerCase()));
    if (sameDir.length === 1) return sameDir[0];
  }
  return files.length === 1 && files[0].isPrimary ? files[0] : undefined;
}

export function SubtitlePlayer({ row, index, search, results, onSwitch, onOpen, onReveal, onClose }: {
  row: HistoryRow; index?: number; search: string; results: HistoryRow[];
  onSwitch: (row: HistoryRow) => void; onOpen: (path: string) => void;
  onReveal: (path: string) => void; onClose: () => void;
}) {
  const { tr } = useI18n();
  const [query, setQuery] = useState(index === undefined ? '' : search);
  const [matches, setMatches] = useState<SubtitleMatch[]>(index === undefined ? [] : row.subtitleMatches || []);
  const [searching, setSearching] = useState(false);
  const [searchFailed, setSearchFailed] = useState(false);
  const [request, setRequest] = useState<{ cue?: SubtitleMatch }>({ cue: index === undefined ? undefined : row.subtitleMatches?.[index] });
  const [files, setFiles] = useState<RemoteFileItem[]>();
  const [chosen, setChosen] = useState<RemoteFileItem>();
  const [error, setError] = useState('');
  const [blocked, setBlocked] = useState(false);
  const media = useRef<HTMLMediaElement | null>(null);
  const cue = request.cue;
  const active = files && (chosen ?? (cue ? matchingMedia(files, cue)
    : files.find(f => f.isPrimary) ?? (files.length === 1 ? files[0] : undefined)));
  const rows = index === undefined ? [] : results.filter(r => r.subtitleMatches?.length);
  const term = query.trim();

  useEffect(() => {
    setSearchFailed(false);
    setSearching(Boolean(term));
    if (!term) { setMatches([]); return; }
    let stale = false;
    const timer = setTimeout(() => {
      mediaRpc<SubtitleMatch[]>('historySubtitleMatches', { id: row.id, search: term })
        .then(hits => { if (!stale) setMatches(hits); })
        .catch(() => { if (!stale) setSearchFailed(true); })
        .finally(() => { if (!stale) setSearching(false); });
    }, 180);
    return () => { stale = true; clearTimeout(timer); };
  }, [row.id, term]);
  const failure = tr('无法播放，请检查文件、格式或访问权限，关闭后重试。', 'Check the file, format or session, then reopen the player.');

  useEffect(() => {
    let closed = false;
    const pending: Promise<RemoteFileMeta & { session?: string }> = isTauri()
      ? mediaRpc('playbackOpen', { id: row.id }) : webFileMeta(row.id);
    pending.then(meta => {
      if (closed) return;
      const items = meta.files.filter(f => f.kind === 'video' || f.kind === 'audio');
      if (!items.length) setError(failure);
      setFiles(items);
    }).catch(err => { if (!closed) setError(String(err)); });
    return () => {
      closed = true;
      void pending.then(meta => meta.session && mediaRpc('playbackClose', { session: meta.session })).catch(() => {});
    };
  }, [row.id]);

  useEffect(() => {
    const el = media.current;
    if (!el) return;
    return () => { el.pause(); el.removeAttribute('src'); el.load(); };
  }, [active?.url]);

  useEffect(() => {
    const el = media.current;
    if (!el || !active) return;
    let stale = false;
    setBlocked(false);
    setError('');
    function seek() {
      const player = el!;
      if (player.error) { setError(failure); return; }
      const start = (cue?.startMs ?? 0) / 1000;
      if (start < 0 || !Number.isFinite(start) || start >= player.duration) {
        player.pause();
        setError(tr('时间码超出文件时长，请选择其他台词。', 'Outside the media duration. Choose another line.'));
        return;
      }
      player.currentTime = start;
      player.play().catch(err => {
        if (stale) return;
        if (err.name === 'NotAllowedError') setBlocked(true);
        else if (err.name !== 'AbortError') setError(failure);
      });
    }
    if (el.readyState >= 1) seek();
    else el.addEventListener('loadedmetadata', seek, { once: true });
    return () => { stale = true; el.removeEventListener('loadedmetadata', seek); };
  }, [request, active?.url]);

  return <ModalDialog open title={row.title} onClose={onClose} widthClass="w-[min(94vw,740px)]"
    footer={isTauri() && row.filepath && <>
      <button type="button" onClick={() => onReveal(row.filepath!)}>{tr('显示所在位置', 'Show in folder')}</button>
      <button type="button" onClick={() => onOpen(row.filepath!)}>{tr('打开原文件', 'Open original')}</button>
    </>}>
    <div className="space-y-3 text-[0.8125rem]">
      {rows.length > 1 && <select className="h-9 w-full rounded-xl px-2" aria-label={tr('切换记录', 'Switch recording')}
        value={row.id} onChange={e => onSwitch(rows.find(r => r.id === Number(e.target.value))!)}>
        {rows.map(r => <option value={r.id} key={r.id}>{r.title} · {r.quality || r.info} · #{r.id}</option>)}
      </select>}
      {!files && !error && <p>{tr('正在读取媒体…', 'Opening media…')}</p>}
      {files && files.length > 0 && (files.length > 1 || !files[0].isPrimary) &&
        <select className="h-9 w-full rounded-xl px-2" aria-label={tr('选择媒体文件', 'Choose media')}
          value={active?.url || ''} onChange={e => {
            setChosen(files.find(f => f.url === e.target.value));
            setRequest({});
          }}>
          <option value="" disabled>{tr('请选择与字幕对应的音视频', 'Choose the media for these subtitles')}</option>
          {files.map(f => <option key={f.url} value={f.url}>{f.rel}</option>)}
        </select>}
      {active && <div className="overflow-hidden rounded-xl bg-black">
        {active.kind === 'video'
          ? <video key={active.url} src={active.url} ref={el => { media.current = el; }} controls playsInline preload="metadata"
              onError={() => setError(failure)} onPlay={() => setBlocked(false)} className="max-h-[min(37vh,340px)] w-full" />
          : <audio key={active.url} src={active.url} ref={el => { media.current = el; }} controls preload="metadata"
              onError={() => setError(failure)} onPlay={() => setBlocked(false)} className="w-full" />}
      </div>}
      {error && <p role="alert" className="text-[var(--danger)]">{error}</p>}
      {blocked && <button type="button" className="flex items-center gap-1 rounded-xl bg-[var(--accent-soft)] px-3 py-2 text-[var(--accent)]"
        onClick={() => media.current?.play().catch(() => setError(failure))}><Play size={15} />{tr('从此处播放', 'Play from here')}</button>}
      {files && files.length > 0 && <>
        <div className="sift-search-pill flex h-9 items-center gap-2 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-subtle)] px-3 text-[var(--text-muted)]">
          <Search size={15} aria-hidden="true" />
          <input type="search" aria-label={tr('搜索当前视频字幕', 'Search subtitles in this video')}
            placeholder={tr('搜索当前视频字幕', 'Search subtitles in this video')}
            className="min-w-0 flex-1 bg-transparent text-[var(--text-primary)] outline-none [&::-webkit-search-cancel-button]:hidden"
            value={query} onChange={e => setQuery(e.target.value)} />
          {term && !searching && !searchFailed && matches.length > 0 &&
            <span className="text-xs tabular-nums">{matches.length === 100 ? tr('前 100 条', 'First 100') : matches.length}</span>}
          {query && <button type="button" aria-label={tr('清空字幕搜索', 'Clear subtitle search')} onClick={() => setQuery('')}><X size={15} /></button>}
        </div>
        {term && <div key={term} className="sift-scroll max-h-[min(17vh,140px)] overscroll-contain text-[var(--text-muted)]">
          {searching ? tr('搜索中…', 'Searching…') : searchFailed ? tr('字幕搜索失败', 'Subtitle search failed')
            : matches.length === 0 ? tr('当前视频没有匹配的字幕', 'No matching subtitles in this video')
            : <SubtitleHits matches={matches} search={term}
                active={matches.findIndex(m => m.startMs === cue?.startMs && m.filepath === cue.filepath && m.text === cue.text)}
                onPlay={i => {
                  if (cue && matches[i].filepath !== cue.filepath) setChosen(undefined);
                  setRequest({ cue: matches[i] });
                }} />}
        </div>}
      </>}
    </div>
  </ModalDialog>;
}
