import { useState } from 'react';
import { Captions } from 'lucide-react';
import type { SubtitleMatch } from '../types';
import { useI18n } from '../lib/i18n';

function highlight(text: string, search: string) {
  const term = search.trim().replace(/[.*+?^`{}()|[\]\\]/g, '\\$&');
  if (!term) return text;
  return text.split(new RegExp('(' + term + ')', 'ig')).map((part, index) =>
    index % 2 ? <mark className="rounded bg-amber-300/40 text-inherit" key={index}>{part}</mark> : part);
}

export function SubtitleHits({ matches, search, active, onPlay }: {
  matches: SubtitleMatch[];
  search: string;
  active?: number;
  onPlay: (index: number) => void;
}) {
  const { tr } = useI18n();
  const [expanded, setExpanded] = useState(false);
  const showAll = expanded || active !== undefined;
  return <div className="mt-1.5 space-y-1">
    {matches.slice(0, showAll ? matches.length : 3).map((m, i) =>
      <button key={i} type="button" aria-current={active === i || undefined}
        title={tr('从这里播放', 'Play from here')}
        onClick={e => { e.currentTarget.focus({ preventScroll: true }); onPlay(i); }}
        className="flex w-full items-start gap-1.5 rounded-lg bg-[var(--bg-subtle)] px-2 py-1.5 text-left text-[0.75rem] text-[var(--text-secondary)] hover:bg-[var(--accent-soft)] aria-current:bg-[var(--accent-soft)]">
        <Captions aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />
        <span className="shrink-0 font-mono font-semibold tabular-nums text-[var(--accent)]">{m.timecode}</span>
        {m.lang && <span className="rounded bg-[var(--bg-subtle-hover)] px-1 text-[0.66rem]">{m.lang}</span>}
        <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{highlight(m.text, search)}</span>
      </button>)}
    {matches.length > 3 && active === undefined && <button type="button" onClick={() => setExpanded(!expanded)}
      className="px-1 py-1 text-[0.72rem] text-[var(--accent)]">
      {expanded ? tr('收起', 'Show less') : tr('展开其余命中', 'Show more matches')}
    </button>}
  </div>;
}
