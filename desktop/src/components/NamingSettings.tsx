import { useEffect, useRef, useState } from 'react';
import { useI18n } from '../lib/i18n';
import { mediaRpc } from '../lib/ipc';
import type { AppSettings } from '../types';

const defaults = {
  filename_template: 'title_quality', subfolder: 'none',
  custom_filename: '{uploader} - {title} [{quality}]', custom_subfolder: '{platform}/{uploader}/{date}',
};
type Rules = typeof defaults;

export function NamingSettings({ settings, onSave }: { settings: AppSettings; onSave: (rules: Rules) => void }) {
  const { tr } = useI18n();
  const { filename_template, subfolder, custom_filename, custom_subfolder } = settings;
  const [draft, setDraft] = useState({ filename_template, subfolder, custom_filename, custom_subfolder });
  const [preview, setPreview] = useState('');
  const [error, setError] = useState('');
  const inputs = useRef<Record<string, HTMLInputElement | null>>({});
  const dirty = (Object.keys(defaults) as (keyof Rules)[]).some(key => draft[key] !== settings[key]);

  useEffect(() => {
    let current = true;
    setPreview('');
    setError('');
    const timer = window.setTimeout(() => {
      mediaRpc<string>('namingPreview', draft)
        .then(path => { if (current) setPreview(path); })
        .catch(err => { if (current) setError(String(err)); });
    }, 160);
    return () => { current = false; window.clearTimeout(timer); };
  }, [draft, settings.download_dir]);

  const field = (mode: 'filename_template' | 'subfolder', label: string, options: Record<string, string>) => {
    const key = mode === 'subfolder' ? 'custom_subfolder' : 'custom_filename';
    function insert(token: string) {
      const input = inputs.current[key]!;
      const start = input.selectionStart ?? input.value.length;
      const value = input.value.slice(0, start) + token + input.value.slice(input.selectionEnd ?? start);
      setDraft({ ...draft, [key]: value });
      input.focus();
      requestAnimationFrame(() => input.setSelectionRange(start + token.length, start + token.length));
    }
    return (
      <div className="min-w-0 space-y-1.5">
        <label className="block" htmlFor={mode}>{label}</label>
        <select className="h-9 w-full rounded-xl px-2" id={mode} value={draft[mode]}
          onChange={e => setDraft({ ...draft, [mode]: e.target.value })}>
          {Object.entries(options).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
          <option value="custom">{tr('自定义', 'Custom')}</option>
        </select>
        {draft[mode] === 'custom' && <>
          <input ref={el => { inputs.current[key] = el; }} aria-label={label + tr('模板', ' template')}
            className="h-9 w-full rounded-xl px-2 font-mono" value={draft[key]} spellCheck={false}
            onChange={e => setDraft({ ...draft, [key]: e.target.value })} />
          <div className="flex flex-wrap gap-1">
            {['title', 'platform', 'uploader', 'id', 'quality', 'date', 'type'].map(v =>
              <button type="button" key={v} className="rounded-md bg-[var(--accent-soft)] px-1.5 py-1 text-[0.69rem] text-[var(--accent)]"
                onClick={() => insert('{' + v + '}')}>{'{'}{v}{'}'}</button>)}
          </div>
          <p className="text-[var(--text-muted)]">{mode === 'subfolder'
            ? tr('用 / 分隔，最多三级', 'Separate up to 3 levels with /')
            : tr('不用填扩展名，日期取本地入队日', 'Omit the extension. Date uses local queue time.')}</p>
        </>}
      </div>
    );
  };

  return <section className="space-y-3 rounded-2xl bg-[var(--bg-subtle)] p-3.5 text-[0.75rem]">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <strong>{tr('命名与归档', 'Naming & folders')}</strong>
      <div className="flex gap-3 text-[var(--accent)]">
        <button type="button" onClick={() => setDraft({ ...defaults, filename_template: 'custom', subfolder: 'custom' })}>
          {tr('按作者和日期归档', 'Creator & date example')}
        </button>
        <button type="button" onClick={() => setDraft(defaults)}>{tr('恢复默认', 'Reset')}</button>
      </div>
    </div>
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
      {field('filename_template', tr('文件名格式', 'Filename'), {
        title_quality: tr('标题 [清晰度]', 'Title [Quality]'), title: tr('标题', 'Title'),
        title_id: tr('标题 [视频ID]', 'Title [ID]'), uploader_title: tr('作者 - 标题', 'Creator - Title'),
      })}
      {field('subfolder', tr('子文件夹整理', 'Folders'), {
        none: tr('不额外分层', 'No extra folders'), platform: tr('平台', 'Platform'), platform_uploader: tr('平台 / 作者', 'Platform / Creator'),
      })}
    </div>
    <div aria-live="polite" className="space-y-1 rounded-xl bg-[var(--bg-surface-solid)] p-3">
      <p className="text-[var(--text-secondary)]">{tr('示例路径 · 实际格式和重名编号可能变化', 'Example path · Format and collision suffix may vary')}</p>
      {error ? <p role="alert" className="text-[var(--danger)]">{error}</p>
        : <output className="block break-all font-mono">{preview || '…'}</output>}
    </div>
    <div className="flex items-center justify-between gap-3">
      <p className="text-[var(--text-secondary)]">{tr('适用于新视频、音频和片段。图文仅用目录规则，网盘、直链、BT 和 Telegram 保留原名。', 'New video, audio and clips. Posts use folders only. Cloud, direct, BT and Telegram keep their names.')}</p>
      <button type="button" disabled={!dirty || !preview} onClick={() => onSave(draft)}
        className="shrink-0 rounded-xl bg-[var(--accent)] px-3 py-2 text-[var(--on-accent)] disabled:opacity-50">
        {dirty ? tr('应用规则', 'Apply rules') : tr('已应用', 'Applied')}
      </button>
    </div>
  </section>;
}
