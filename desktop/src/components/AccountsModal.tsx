import React, { useEffect, useRef, useState } from 'react';
import { motion } from 'framer-motion';
import {
  CheckCircle2,
  Cloud,
  FolderOpen,
  Globe,
  HardDrive,
  Loader2,
  LogOut,
  QrCode,
  RefreshCw,
  Send,
  Upload,
} from 'lucide-react';
import { ModalDialog } from './ModalDialog';
import type { BiliAccount, CloudStatus, PanAccountView, SiteLoginItem, TgStatus } from '../types';
import { useI18n } from '../lib/i18n';
import { isWebRemote, mediaRpc, panRpc, pickFile } from '../lib/ipc';
import { SPRING_SNAPPY } from '../lib/motion';

type AccountTab = 'sites' | 'pan' | 'telegram' | 'gdrive';

interface AccountsModalProps {
  open: boolean;
  initialTab?: AccountTab;
  initialSiteUrl?: string;
  focusSite?: string;
  reason?: string;
  onClose: () => void;
  onSiteLoginComplete?: (siteKey: string) => void;
  biliAccount: BiliAccount;
  siteLogins: SiteLoginItem[];
  panAccounts: PanAccountView[];
  tgStatus: TgStatus;
  gdrive: { available: boolean; connected: boolean; email: string };
  cloudStatus?: CloudStatus;
  cloudUploadEnabled?: boolean;
  cloudKeepLocal?: boolean;
  onUpdateCloudToggles?: (patch: { cloud_upload?: boolean; cloud_keep_local?: boolean }) => Promise<void> | void;
  browserAvailable: boolean;
  browserName: string;
  cryptoLabel: string;
  onRefreshAll: () => void;
  onNotify: (tone: 'info' | 'success' | 'warning' | 'error', title: string, detail?: string) => void;
}

const TABS: Array<{
  id: AccountTab;
  zh: string;
  en: string;
  icon: React.ComponentType<{ className?: string; style?: React.CSSProperties }>;
}> = [
  { id: 'sites', zh: '视频网站', en: 'Sites', icon: Globe },
  { id: 'pan', zh: '网盘', en: 'Cloud Drives', icon: HardDrive },
  { id: 'telegram', zh: 'Telegram', en: 'Telegram', icon: Send },
  { id: 'gdrive', zh: '云端归档', en: 'Cloud Sync', icon: Cloud },
];

function isBiliSite(value: string) {
  return /^(?:https?:\/\/)?(?:[\w-]+\.)*(?:bilibili\.com|b23\.tv)(?:[/?#:]|$)/i.test(value);
}

// Cache only in memory, keyed by the timestamp of this login.
const profiles = new Map<string, Promise<string>>();
function loadProfile(site: SiteLoginItem) {
  const id = site.key + ':' + site.saved;
  let pending = profiles.get(id);
  if (!pending) {
    pending = mediaRpc<string>('siteProfile', { key: site.key }, 90).catch(() => '');
    profiles.set(id, pending);
    void pending.then(name => { if (!name) profiles.delete(id); });
  }
  return pending;
}

export const AccountsModal: React.FC<AccountsModalProps> = ({
  open,
  initialTab = 'sites',
  initialSiteUrl = '',
  focusSite = '',
  reason = '',
  onClose,
  onSiteLoginComplete,
  biliAccount,
  siteLogins,
  panAccounts,
  tgStatus,
  gdrive,
  cloudStatus,
  cloudUploadEnabled,
  cloudKeepLocal,
  onUpdateCloudToggles,
  browserAvailable,
  browserName,
  cryptoLabel,
  onRefreshAll,
  onNotify,
}) => {
  const { tr, tPlatform } = useI18n();
  const [tab, setTab] = useState<AccountTab>(initialTab);
  const [verifyingSites, setVerifyingSites] = useState(false);
  // Run fast, zero-browser session verification when the Sites tab opens so expired
  // accounts (e.g. YouTube) immediately display as expired instead of stale green.
  useEffect(() => {
    if (!open || tab !== 'sites' || isWebRemote()) return;
    let disposed = false;
    setVerifyingSites(true);
    void mediaRpc<SiteLoginItem[]>('siteLoginVerify', {}, 25)
      .then(() => {
        if (!disposed) onRefreshAll();
      })
      .catch(() => {})
      .finally(() => {
        if (!disposed) setVerifyingSites(false);
      });
    return () => { disposed = true; };
  }, [open, tab]);
  const [names, setNames] = useState<Record<string, string>>({});
  useEffect(() => {
    if (!open || tab !== 'sites' || isWebRemote()) return;
    let disposed = false;
    // Skip sites that are already expired or already have a persisted account name cached on disk.
    const remaining = siteLogins
      .filter(s => s.loggedIn && !s.expired && !s.account)
      .sort((a, b) => Number(['x.com', 'youtube.com'].includes(a.key)) - Number(['x.com', 'youtube.com'].includes(b.key)));
    const worker = async () => {
      while (!disposed && remaining.length) {
        const s = remaining.shift()!;
        const name = await loadProfile(s);
        if (!disposed) setNames(prev => ({ ...prev, [s.key + ':' + s.saved]: name }));
      }
    };
    void worker();
    void worker();
    return () => { disposed = true; };
  }, [open, tab, siteLogins]);
  const pollTimer = useRef<number | null>(null);
  const sitePollTimer = useRef<number | null>(null);
  const siteLoginSeq = useRef(0);

  // Bili QR
  const [showBili, setShowBili] = useState(false);
  const biliRequest = useRef(0);
  const [biliMode, setBiliMode] = useState<'tv' | 'web'>('tv');
  const [biliQr, setBiliQr] = useState<{ qrId: string; image: string; hint: string; status: string } | null>(null);
  const [biliLoading, setBiliLoading] = useState(false);

  // Site login
  const [customSiteUrl, setCustomSiteUrl] = useState('');
  const [activeLoginSite, setActiveLoginSite] = useState<{
    key: string;
    name: string;
    status?: string;
    hint?: string;
    relogin?: boolean;
  } | null>(null);
  const [siteBusy, setSiteBusy] = useState(false);

  // Pan QR
  const [panQr, setPanQr] = useState<{ provider: string; id: string; image: string; hint: string; state: string } | null>(null);
  const [panBusy, setPanBusy] = useState(false);

  // Telegram
  const [tgLogin, setTgLogin] = useState<{
    stage?: string;
    qrImage?: string;
    hint?: string;
    error?: string;
    codeVia?: string;
  } | null>(null);
  const [tgPhone, setTgPhone] = useState('');
  const [tgCode, setTgCode] = useState('');
  const [tgPwd, setTgPwd] = useState('');
  const [tgApiId, setTgApiId] = useState('');
  const [tgApiHash, setTgApiHash] = useState('');
  const [tgBusy, setTgBusy] = useState(false);

  // Cloud Sync (Google Drive / Quark Drive / rclone)
  const [gdBusy, setGdBusy] = useState(false);
  const [cloudBusy, setCloudBusy] = useState(false);
  const [inspectCloud, setInspectCloud] = useState<'gdrive' | 'quark' | 'rclone'>('gdrive');
  const [rcloneRefreshing, setRcloneRefreshing] = useState(false);
  const [rcloneTesting, setRcloneTesting] = useState(false);
  const [rcloneTestRes, setRcloneTestRes] = useState<{ ok: boolean; message: string; latencyMs?: number } | null>(null);
  const [quarkBaseDraft, setQuarkBaseDraft] = useState('Sift');
  const [rcloneRemoteDraft, setRcloneRemoteDraft] = useState('');
  const [rcloneBaseDraft, setRcloneBaseDraft] = useState('Sift');
  const [rcloneBinDraft, setRcloneBinDraft] = useState('');
  const [rcloneConfigDraft, setRcloneConfigDraft] = useState('');

  useEffect(() => {
    if (!open) return;
    const first = (cloudStatus?.selectedProviders?.[0] || cloudStatus?.activeProvider || 'gdrive') as 'gdrive' | 'quark' | 'rclone';
    setInspectCloud(first);
  }, [open]);

  useEffect(() => {
    if (!open) return;
    setQuarkBaseDraft(cloudStatus?.quark?.basePath || 'Sift');
    setRcloneRemoteDraft(cloudStatus?.rclone?.remote || '');
    setRcloneBaseDraft(cloudStatus?.rclone?.basePath || 'Sift');
    setRcloneBinDraft(cloudStatus?.rclone?.customBin || '');
    setRcloneConfigDraft(cloudStatus?.rclone?.configPath || '');
    setRcloneTestRes(null);
  }, [open, cloudStatus?.quark?.basePath, cloudStatus?.rclone?.remote, cloudStatus?.rclone?.basePath, cloudStatus?.rclone?.customBin, cloudStatus?.rclone?.configPath]);

  const stopSitePolling = () => {
    siteLoginSeq.current++;
    if (sitePollTimer.current) {
      window.clearInterval(sitePollTimer.current);
      sitePollTimer.current = null;
    }
  };

  const stopPolling = () => {
    biliRequest.current++;
    if (pollTimer.current) {
      window.clearInterval(pollTimer.current);
      pollTimer.current = null;
    }
    stopSitePolling();
  };

  useEffect(() => {
    if (open) {
      setTab(initialTab);
      const targetBili = isBiliSite(focusSite || initialSiteUrl);
      setShowBili(targetBili);
      setCustomSiteUrl(targetBili || focusSite ? '' : initialSiteUrl);
    } else {
      stopPolling();
      setBiliQr(null);
      setActiveLoginSite(null);
      setPanQr(null);
      setTgLogin(null);
    }
    return stopPolling;
  }, [open, initialTab, initialSiteUrl, focusSite]);

  // ---- Bilibili QR
  const startBiliQr = async (mode: 'tv' | 'web') => {
    stopPolling();
    const request = biliRequest.current;
    setBiliLoading(true);
    setBiliMode(mode);
    try {
      const res = await mediaRpc<{ qrId: string; image: string; hint: string }>('biliQrStart', { mode });
      if (request !== biliRequest.current) return;
      setBiliQr({ ...res, status: 'waiting' });
      pollTimer.current = window.setInterval(async () => {
        try {
          const p = await mediaRpc<{ status: string; message?: string }>('biliQrPoll', { qrId: res.qrId });
          if (request !== biliRequest.current) return;
          setBiliQr((cur) => (cur ? { ...cur, status: p.status } : null));
          if (p.status === 'success') {
            stopPolling();
            setBiliQr(null);
            setShowBili(false);
            onNotify('success', 'B站登录成功');
            onRefreshAll();
            onSiteLoginComplete?.('bilibili.com');
          } else if (p.status === 'expired' || p.status === 'error') {
            stopPolling();
            onNotify('warning', p.message || '二维码已过期，请刷新');
          }
        } catch {
          if (request === biliRequest.current) stopPolling();
        }
      }, 1800);
    } catch (e) {
      onNotify('error', '获取 B站二维码失败', e instanceof Error ? e.message : String(e));
    } finally {
      setBiliLoading(false);
    }
  };

  const logoutBili = async () => {
    await mediaRpc('biliLogout').catch(() => {});
    onNotify('info', '已退出 B站账号');
    onRefreshAll();
  };

  // ---- Site Login
  const videoSites: SiteLoginItem[] = [
    { key: 'bilibili.com', name: 'B站', url: 'https://www.bilibili.com/', loggedIn: biliAccount.loggedIn, expired: biliAccount.expired, source: biliAccount.source, count: 0, saved: 0 },
    ...siteLogins.filter(s => !isBiliSite(s.key)),
  ].sort((a, b) => {
    if (focusSite) {
      if (a.key === focusSite && b.key !== focusSite) return -1;
      if (b.key === focusSite && a.key !== focusSite) return 1;
    }
    const score = (x: SiteLoginItem) =>
      x.loggedIn && !x.expired ? 2 : x.loggedIn && x.expired ? 1 : 0;
    return score(b) - score(a);
  });
  const focusedSiteItem = focusSite ? videoSites.find((v) => v.key === focusSite) : undefined;

  const openSiteLogin = async (key: string, url = '') => {
    if (isBiliSite(key || url)) {
      setShowBili(true);
      return;
    }
    stopSitePolling();
    const seq = ++siteLoginSeq.current;
    setSiteBusy(true);
    try {
      const res = await mediaRpc<{ key: string; name: string; relogin?: boolean }>('siteLoginOpen', { key, url });
      if (seq !== siteLoginSeq.current) return;
      setActiveLoginSite({
        key: res.key,
        name: res.name,
        status: 'waiting',
        relogin: res.relogin,
        hint: tr('请在弹出的浏览器窗口完成登录，关闭窗口后自动保存持久会话（也可点右侧「已完成，保存会话」）', 'Sign in inside the browser window and close it to save automatically (or click Save Session).'),
      });
      sitePollTimer.current = window.setInterval(async () => {
        try {
          const poll = await mediaRpc<{
            status: string;
            hint?: string;
            message?: string;
            name?: string;
            account?: string;
            count?: number;
          }>('siteLoginPoll', { key: res.key }, 15);
          if (seq !== siteLoginSeq.current) return;
          if (poll.status === 'success') {
            stopSitePolling();
            setActiveLoginSite(null);
            const detail = [poll.account, poll.count ? `${poll.count} 条 Cookie · 持久会话已保存` : '持久会话已保存']
              .filter(Boolean)
              .join(' · ');
            onNotify('success', `${poll.name || res.name} 登录成功`, detail);
            onRefreshAll();
            onSiteLoginComplete?.(res.key);
          } else if (poll.status === 'canceled' || poll.status === 'idle') {
            stopSitePolling();
            setActiveLoginSite(null);
          } else if (poll.status === 'error') {
            stopSitePolling();
            setActiveLoginSite(null);
            onNotify('error', '保存登录状态失败', poll.message);
          } else {
            setActiveLoginSite((cur) => (cur ? { ...cur, status: poll.status, hint: poll.hint || cur.hint } : null));
          }
        } catch {
          // transient poll failure while browser window starts; retry next tick
        }
      }, 1200);
    } catch (e) {
      onNotify('error', '无法打开登录窗口', e instanceof Error ? e.message : String(e));
    } finally {
      setSiteBusy(false);
    }
  };

  const finishSiteLogin = async () => {
    if (!activeLoginSite) return;
    const finishedKey = activeLoginSite.key;
    stopSitePolling();
    setSiteBusy(true);
    try {
      const res = await mediaRpc<{ name: string; count: number }>('siteLoginFinish', {
        key: finishedKey,
      });
      setActiveLoginSite(null);
      onNotify('success', `${res.name} 登录信息已加密保存`, `共读取 ${res.count} 条 Cookie · 持久会话已保存`);
      onRefreshAll();
      onSiteLoginComplete?.(finishedKey);
    } catch (e) {
      onNotify('error', '读取登录状态失败', e instanceof Error ? e.message : String(e));
    } finally {
      setSiteBusy(false);
    }
  };

  const logoutSite = async (key: string, name: string) => {
    await mediaRpc('siteLoginLogout', { key }).catch(() => {});
    onNotify('info', `已退出 ${name}`);
    onRefreshAll();
  };

  // ---- Pan QR Login
  const startPanQr = async (provider: string) => {
    stopPolling();
    setPanBusy(true);
    try {
      const qr = await panRpc<{ id: string; image: string; hint: string }>('startQR', { provider });
      setPanQr({ provider, ...qr, state: 'waiting' });
      pollTimer.current = window.setInterval(async () => {
        try {
          const poll = await panRpc<{ state: string }>('pollQR', { provider, qrId: qr.id });
          setPanQr((cur) => (cur ? { ...cur, state: poll.state } : null));
          if (poll.state === 'confirmed') {
            stopPolling();
            setPanQr(null);
            onNotify('success', '网盘账号登录成功');
            onRefreshAll();
          } else if (poll.state === 'expired' || poll.state === 'rejected') {
            stopPolling();
            onNotify('warning', '网盘二维码已过期或取消');
          }
        } catch {
          stopPolling();
        }
      }, 2000);
    } catch (e) {
      onNotify('error', '获取网盘二维码失败', e instanceof Error ? e.message : String(e));
    } finally {
      setPanBusy(false);
    }
  };

  const logoutPan = async (provider: string) => {
    await panRpc('logout', { provider }).catch(() => {});
    onNotify('info', '已退出网盘账号');
    onRefreshAll();
  };

  // ---- Telegram
  const startTgQr = async () => {
    stopPolling();
    setTgBusy(true);
    try {
      const st = await panRpc<{ stage: string; qrImage?: string; error?: string; hint?: string }>('tgLoginQR');
      setTgLogin(st);
      pollTimer.current = window.setInterval(async () => {
        try {
          const cur = await panRpc<{ stage: string; qrImage?: string; error?: string; hint?: string }>('tgLoginState');
          setTgLogin(cur);
          if (cur.stage === 'done') {
            stopPolling();
            setTgLogin(null);
            onNotify('success', 'Telegram 登录成功');
            onRefreshAll();
          } else if (cur.stage === 'password' || cur.stage === 'error') {
            stopPolling();
          }
        } catch {
          stopPolling();
        }
      }, 1800);
    } catch (e) {
      onNotify('error', '启动 Telegram 扫码失败', e instanceof Error ? e.message : String(e));
    } finally {
      setTgBusy(false);
    }
  };

  const sendTgCode = async () => {
    if (!tgPhone.trim()) return;
    setTgBusy(true);
    try {
      const st = await panRpc<{ stage: string; codeVia?: string }>('tgSendCode', { phone: tgPhone.trim() });
      setTgLogin(st);
    } catch (e) {
      onNotify('error', '发送验证码失败', e instanceof Error ? e.message : String(e));
    } finally {
      setTgBusy(false);
    }
  };

  const submitTgCode = async () => {
    if (!tgCode.trim()) return;
    setTgBusy(true);
    try {
      const st = await panRpc<{ stage: string; hint?: string }>('tgSignIn', { code: tgCode.trim() });
      setTgLogin(st);
      if (st.stage === 'done') {
        setTgLogin(null);
        onNotify('success', 'Telegram 登录成功');
        onRefreshAll();
      }
    } catch (e) {
      onNotify('error', '验证失败', e instanceof Error ? e.message : String(e));
    } finally {
      setTgBusy(false);
    }
  };

  const submitTgPassword = async () => {
    if (!tgPwd) return;
    setTgBusy(true);
    try {
      const st = await panRpc<{ stage: string }>('tgPassword', { password: tgPwd });
      setTgLogin(st);
      if (st.stage === 'done') {
        setTgLogin(null);
        setTgPwd('');
        onNotify('success', 'Telegram 登录成功');
        onRefreshAll();
      }
    } catch (e) {
      onNotify('error', '两步验证密码错误', e instanceof Error ? e.message : String(e));
    } finally {
      setTgBusy(false);
    }
  };

  const saveTgApi = async () => {
    const apiId = Number(tgApiId.trim());
    if (!apiId || !tgApiHash.trim()) return;
    setTgBusy(true);
    try {
      await panRpc('tgSetApi', { apiId, apiHash: tgApiHash.trim() });
      setTgApiHash('');
      onNotify('success', 'Telegram API 凭据已保存');
      onRefreshAll();
    } catch (e) {
      onNotify('error', '保存 API 凭据失败', e instanceof Error ? e.message : String(e));
    } finally {
      setTgBusy(false);
    }
  };

  // ---- Google Drive
  const handleImportGdrive = async () => {
    const path = await pickFile('选择 Google OAuth 客户端密钥文件', [{ name: 'JSON', extensions: ['json'] }]);
    if (!path) return;
    setGdBusy(true);
    try {
      await mediaRpc('gdriveImportClient', { path });
      onNotify('success', '密钥文件已导入，现在可以点击授权连接');
      onRefreshAll();
    } catch (e) {
      onNotify('error', '导入密钥失败', e instanceof Error ? e.message : String(e));
    } finally {
      setGdBusy(false);
    }
  };

  const handleConnectGdrive = async () => {
    setGdBusy(true);
    try {
      await mediaRpc('gdriveConnect', {}, 300);
      onNotify('success', tr('Google Drive 授权成功', 'Google Drive connected'));
      onRefreshAll();
    } catch (e) {
      onNotify('error', tr('Google Drive 授权失败', 'Google Drive authorization failed'), e instanceof Error ? e.message : String(e));
    } finally {
      setGdBusy(false);
    }
  };

  const selectedCloudProviders: Array<'gdrive' | 'quark' | 'rclone'> = (
    cloudStatus?.selectedProviders !== undefined
      ? cloudStatus.selectedProviders
      : cloudStatus?.activeProvider
        ? [cloudStatus.activeProvider]
        : ['gdrive']
  ).filter((p): p is 'gdrive' | 'quark' | 'rclone' => p === 'gdrive' || p === 'quark' || p === 'rclone');
  const effectiveCloudEnabled = cloudUploadEnabled ?? Boolean(cloudStatus?.enabled);
  const effectiveCloudKeepLocal = cloudKeepLocal ?? (cloudStatus?.keepLocal ?? true);
  const webRemote = isWebRemote();

  const handleToggleCloudProvider = async (provider: 'gdrive' | 'quark' | 'rclone') => {
    if (webRemote || cloudBusy) return;
    setCloudBusy(true);
    setRcloneTestRes(null);
    const exists = selectedCloudProviders.includes(provider);
    const next = exists
      ? selectedCloudProviders.filter((id) => id !== provider)
      : [...selectedCloudProviders, provider];
    if (!exists) setInspectCloud(provider);
    try {
      await mediaRpc('cloudConfigure', { cloudProviders: next });
      onRefreshAll();
      const label = provider === 'quark' ? tr('夸克网盘', 'Quark Drive') : provider === 'rclone' ? 'rclone' : 'Google Drive';
      onNotify(
        'info',
        exists
          ? tr(`已取消勾选归档目标：${label}`, `Removed ${label} from archive targets`)
          : tr(`已勾选归档目标：${label}`, `Added ${label} to archive targets`),
      );
    } catch (e) {
      onNotify('error', tr('更新归档目标失败', 'Failed to update archive targets'), e instanceof Error ? e.message : String(e));
    } finally {
      setCloudBusy(false);
    }
  };

  const handleToggleCloudMaster = async (patch: { cloud_upload?: boolean; cloud_keep_local?: boolean }) => {
    if (webRemote || cloudBusy) return;
    setCloudBusy(true);
    try {
      if (onUpdateCloudToggles) {
        await onUpdateCloudToggles(patch);
      } else {
        await mediaRpc('cloudConfigure', {
          ...(patch.cloud_upload !== undefined ? { cloudUpload: patch.cloud_upload } : {}),
          ...(patch.cloud_keep_local !== undefined ? { cloudKeepLocal: patch.cloud_keep_local } : {}),
        });
      }
      onRefreshAll();
    } catch (e) {
      onNotify('error', tr('更新云端归档开关失败', 'Failed to update cloud sync toggle'), e instanceof Error ? e.message : String(e));
    } finally {
      setCloudBusy(false);
    }
  };

  const handleSaveQuarkCloud = async () => {
    if (webRemote || cloudBusy) return;
    setCloudBusy(true);
    try {
      await mediaRpc('cloudConfigure', {
        quarkBasePath: quarkBaseDraft.trim() || 'Sift',
        ...(selectedCloudProviders.length === 0 ? { cloudProviders: ['quark'] } : {}),
      });
      onRefreshAll();
      onNotify('success', tr('夸克网盘归档目录已保存', 'Quark archive folder saved'));
    } catch (e) {
      onNotify('error', tr('保存夸克归档设置失败', 'Failed to save Quark archive settings'), e instanceof Error ? e.message : String(e));
    } finally {
      setCloudBusy(false);
    }
  };

  const handleRefreshRclone = async () => {
    if (rcloneRefreshing) return;
    setRcloneRefreshing(true);
    try {
      await mediaRpc('cloudRcloneRefresh', {}, 20);
      onRefreshAll();
    } catch (e) {
      onNotify('error', tr('重新检测 rclone 失败', 'Failed to probe rclone'), e instanceof Error ? e.message : String(e));
    } finally {
      setRcloneRefreshing(false);
    }
  };

  const handleSaveRclone = async (silent = false) => {
    if (webRemote) return true;
    setCloudBusy(true);
    try {
      await mediaRpc('cloudConfigure', {
        rcloneRemote: rcloneRemoteDraft.trim(),
        rcloneBasePath: rcloneBaseDraft.trim() || 'Sift',
        rcloneBin: rcloneBinDraft.trim(),
        rcloneConfig: rcloneConfigDraft.trim(),
        ...(selectedCloudProviders.length === 0 ? { cloudProviders: ['rclone'] } : {}),
      });
      onRefreshAll();
      if (!silent) {
        onNotify('success', tr('rclone 归档配置已保存', 'rclone configuration saved'));
      }
      return true;
    } catch (e) {
      onNotify('error', tr('保存 rclone 配置失败', 'Failed to save rclone configuration'), e instanceof Error ? e.message : String(e));
      return false;
    } finally {
      setCloudBusy(false);
    }
  };

  const handleTestRclone = async () => {
    if (rcloneTesting) return;
    setRcloneTestRes(null);
    if (!webRemote) {
      const saved = await handleSaveRclone(true);
      if (!saved) return;
    }
    setRcloneTesting(true);
    try {
      const res = await mediaRpc<{ ok: boolean; message: string; latencyMs?: number }>('cloudRcloneTest', {}, 25);
      setRcloneTestRes(res);
      onRefreshAll();
      if (res.ok) {
        onNotify('success', tr('rclone 连通性测试通过', 'rclone connection test passed'), res.message);
      } else {
        onNotify('warning', tr('rclone 连通性测试失败', 'rclone connection test failed'), res.message);
      }
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e);
      setRcloneTestRes({ ok: false, message: msg });
      onNotify('error', tr('测试连接出错', 'Connection test error'), msg);
    } finally {
      setRcloneTesting(false);
    }
  };

  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title={tr('账号中心', 'Accounts')}
      subtitle={tr(
        `所有登录凭据仅经由${cryptoLabel || '本机安全存储'}加密保存`,
        'All credentials are encrypted and stored locally on this device',
      )}
      widthClass="w-[min(94vw,820px)]"
    >
      {/* Tab switcher */}
      <div className="mb-4 flex flex-wrap gap-1 rounded-xl p-1" style={{ background: 'var(--bg-subtle)' }}>
        {TABS.map((t) => {
          const Icon = t.icon;
          const active = tab === t.id;
          return (
            <button
              key={t.id}
              type="button"
              onClick={() => {
                if (t.id === tab) return;
                stopPolling();
                setBiliQr(null);
                setShowBili(false);
                setTab(t.id);
              }}
              className="relative flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-[0.75rem] font-medium transition-colors"
              style={{ color: active ? 'var(--text-primary)' : 'var(--text-secondary)' }}
            >
              {active && (
                <motion.span
                  layoutId="sift-acc-tab"
                  transition={SPRING_SNAPPY}
                  className="absolute inset-0 rounded-lg"
                  style={{ background: 'var(--bg-surface-solid)', boxShadow: '0 1px 2px rgba(0,0,0,0.08)' }}
                />
              )}
              <Icon className="relative z-10 h-3.5 w-3.5" style={{ color: active ? 'var(--accent)' : 'currentColor' }} />
              <span className="relative z-10">{tr(t.zh, t.en)}</span>
            </button>
          );
        })}
      </div>

      {tab === 'sites' && showBili && (
        <ModalDialog open onClose={() => { stopPolling(); setBiliQr(null); setShowBili(false); }}
          title={tr('B站扫码登录', 'Bilibili sign-in')} widthClass="w-[min(92vw,440px)]">
          <div className="space-y-4 text-center py-2">
            {biliQr ? (
              <div className="space-y-3">
                <img src={biliQr.image} alt={tr('B站登录二维码', 'Bilibili QR Code')} className="mx-auto h-44 w-44 rounded-2xl bg-white p-2 shadow" />
                <p className="text-[0.78125rem]" style={{ color: 'var(--text-secondary)' }}>
                  {biliQr.status === 'scanned' ? tr('已扫码，请在手机上确认登录', 'Scanned — confirm sign-in on your phone') : biliQr.hint}
                </p>
                <button
                  type="button"
                  onClick={() => startBiliQr(biliMode)}
                  className="text-[0.75rem] underline"
                  style={{ color: 'var(--accent)' }}
                >
                  {tr('刷新二维码', 'Refresh QR')}
                </button>
              </div>
            ) : (
              <div className="py-6 space-y-3">
                <p className="text-[0.8125rem]" style={{ color: 'var(--text-secondary)' }}>
                  {tr('扫码登录 B站以解锁 1080P+ / 4K / 大会员清晰度与收藏夹批量解析', 'Sign in to Bilibili via QR to unlock 1080p+ / 4K streams and favorites')}
                </p>
                <div className="flex justify-center gap-2.5">
                  <button
                    type="button"
                    disabled={biliLoading}
                    onClick={() => startBiliQr('tv')}
                    className="flex items-center gap-1.5 rounded-xl px-4 py-2 text-[0.78125rem] font-semibold"
                    style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                  >
                    {biliLoading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <QrCode className="h-3.5 w-3.5" />}
                    {tr('长效扫码登录（推荐）', 'QR Sign In (Recommended)')}
                  </button>
                  <button
                    type="button"
                    disabled={biliLoading}
                    onClick={() => startBiliQr('web')}
                    className="rounded-xl px-3.5 py-2 text-[0.78125rem] font-medium hover:bg-[var(--bg-subtle-hover)]"
                    style={{ background: 'var(--bg-subtle)', color: 'var(--text-primary)' }}
                  >
                    {tr('网页版扫码', 'Web QR')}
                  </button>
                </div>
              </div>
            )}
          </div>
        </ModalDialog>
      )}

      {/* Video sites */}
      {tab === 'sites' && (
        <div className="space-y-3">
          {!isWebRemote() && <div className="flex items-center justify-between gap-2 text-xs leading-5 text-[var(--text-secondary)]">
            <p className="min-w-0 flex-1">
              {tr(
                '在 Sift 中登录一次即可保存持久会话，同时用于静默读取收藏与下载受限视频（无需重复登录）。',
                'Sign in once inside Sift to save a persistent session shared by silent saved-item sync and restricted downloads.',
              )}
            </p>
            {verifyingSites && (
              <span className="inline-flex shrink-0 items-center gap-1 text-[11px] text-[var(--text-muted)]">
                <Loader2 className="h-3 w-3 animate-spin" />
                {tr('校验状态…', 'Checking…')}
              </span>
            )}
          </div>}
          {focusedSiteItem && !activeLoginSite && focusedSiteItem.key !== 'bilibili.com' && (
            <div
              className="flex flex-wrap items-center justify-between gap-2.5 rounded-2xl p-3.5"
              style={{ background: 'var(--accent-soft)', border: '1px solid var(--border-accent)' }}
            >
              <div className="min-w-0 flex-1 text-[0.78125rem]">
                <p className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                  {reason || tr(`请先登录 ${tPlatform(focusedSiteItem.name)} 账号以读取收藏`, `Sign in to ${tPlatform(focusedSiteItem.name)} to load saved items`)}
                </p>
                <p className="text-[0.71875rem]" style={{ color: 'var(--text-secondary)' }}>
                  {tr('登录完成后将自动保存持久会话并返回收藏列表。', 'Your persistent session will be saved automatically and return to saved items.')}
                </p>
              </div>
              <button
                type="button"
                disabled={!browserAvailable || siteBusy}
                onClick={() => openSiteLogin(focusedSiteItem.key)}
                className="shrink-0 whitespace-nowrap rounded-xl px-3.5 py-1.5 text-[0.75rem] font-semibold disabled:opacity-45"
                style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
              >
                {focusedSiteItem.loggedIn
                  ? tr(`立即重新登录 ${tPlatform(focusedSiteItem.name)}`, `Sign in again to ${tPlatform(focusedSiteItem.name)}`)
                  : tr(`立即登录 ${tPlatform(focusedSiteItem.name)}`, `Sign in to ${tPlatform(focusedSiteItem.name)}`)}
              </button>
            </div>
          )}
          {!browserAvailable && (
            <p className="rounded-xl px-3 py-2 text-[0.75rem]" style={{ background: 'var(--warning-soft)', color: 'var(--warning)' }}>
              {tr('未检测到 Chrome / Edge 浏览器，无法使用独立登录窗口（仍可在设置中导入 cookies.txt）。', 'Chrome / Edge not detected for isolated sign-in (you can still import cookies.txt in Settings).')}
            </p>
          )}

          {activeLoginSite && (
            <div
              className="flex items-center justify-between gap-3 rounded-2xl p-3.5"
              style={{ background: 'var(--accent-soft)', border: '1px solid var(--border-accent)' }}
            >
              <div className="min-w-0 flex-1 text-[0.78125rem]">
                <p className="flex items-center gap-1.5 font-semibold" style={{ color: 'var(--text-primary)' }}>
                  <Loader2 className="h-3.5 w-3.5 animate-spin" style={{ color: 'var(--accent)' }} />
                  {activeLoginSite.status === 'settling'
                    ? tr(`已检测到 ${activeLoginSite.name} 登录，正在保存…`, `${activeLoginSite.name} sign-in detected, saving…`)
                    : tr(`正在等待 ${activeLoginSite.name} 登录…`, `Waiting for ${activeLoginSite.name} sign-in…`)}
                </p>
                <p className="text-[0.71875rem]" style={{ color: 'var(--text-secondary)' }}>
                  {activeLoginSite.hint || tr('登录完成后将自动保存持久会话并关闭窗口', 'Sift will save the persistent session and close the window automatically.')}
                </p>
              </div>
              <div className="flex shrink-0 gap-1.5">
                <button
                  type="button"
                  disabled={siteBusy}
                  onClick={finishSiteLogin}
                  className="shrink-0 whitespace-nowrap rounded-xl px-3 py-1.5 text-[0.75rem] font-semibold"
                  style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                >
                  {siteBusy ? tr('保存中…', 'Saving…') : tr('已完成，保存会话', 'Save Session')}
                </button>
                <button
                  type="button"
                  onClick={() => {
                    stopSitePolling();
                    mediaRpc('siteLoginCancel').catch(() => {});
                    setActiveLoginSite(null);
                  }}
                  className="shrink-0 whitespace-nowrap rounded-xl px-2.5 py-1.5 text-[0.75rem]"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  {tr('取消', 'Cancel')}
                </button>
              </div>
            </div>
          )}

          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
            {videoSites.map((s) => (
              <div
                key={s.key}
                className="grid min-w-0 grid-cols-[1fr_auto] items-center gap-x-2 gap-y-1 rounded-xl px-3.5 py-2.5"
                style={{
                  background: 'var(--bg-subtle)',
                  border: s.key === focusSite ? '1px solid var(--border-accent)' : s.loggedIn && s.expired ? '1px solid color-mix(in srgb, var(--danger) 35%, transparent)' : '1px solid transparent',
                }}
              >
                <p className="min-w-0 break-words text-[0.8125rem] font-medium" style={{ color: 'var(--text-primary)' }}>{tPlatform(s.name)}</p>
                <div className="flex flex-wrap items-center justify-end gap-1">
                  <button
                    type="button"
                    disabled={s.key !== 'bilibili.com' && (!browserAvailable || siteBusy)}
                    onClick={() => openSiteLogin(s.key)}
                    className="whitespace-nowrap rounded-lg px-2.5 py-1 text-[0.71875rem] font-medium transition-colors hover:bg-[var(--bg-subtle-hover)] disabled:opacity-40"
                    style={s.loggedIn && s.expired ? { background: 'var(--accent)', color: 'var(--on-accent)' } : { color: 'var(--accent)' }}
                  >
                    {s.loggedIn && s.expired
                      ? tr('重新登录', 'Sign in again')
                      : s.loggedIn
                        ? tr('重登', 'Relogin')
                        : s.key === 'bilibili.com'
                          ? tr('扫码登录', 'Scan QR')
                          : tr('登录', 'Sign In')}
                  </button>
                  {s.loggedIn && s.source !== 'cookie_file' && (
                    <button
                      type="button"
                      onClick={() => s.key === 'bilibili.com' ? logoutBili() : logoutSite(s.key, s.name)}
                      className="rounded-lg p-1 hover:bg-[var(--bg-subtle-hover)]"
                      style={{ color: 'var(--text-muted)' }}
                      title={tr('清除登录', 'Sign out')}
                      aria-label={tr('退出 ' + s.name, 'Sign out of ' + tPlatform(s.name))}
                    >
                      <LogOut className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
                <div className="col-span-2 min-w-0 space-y-0.5 text-[0.71875rem] leading-4 [overflow-wrap:anywhere]">
                  {s.loggedIn ? <>
                    {s.expired ? (
                      <p className="font-medium text-[var(--danger)]">
                        {[tr('登录已过期，请重新登录', 'Session expired — sign in again'), s.account].filter(Boolean).join(' · ')}
                      </p>
                    ) : s.source === 'cookie_file' ? (
                      <p className="text-[var(--success)]">
                        {s.key === 'bilibili.com'
                          ? [tr('已就绪（cookies.txt）', 'Ready (cookies.txt)'), biliAccount.name, biliAccount.mid && 'UID ' + biliAccount.mid].filter(Boolean).join(' · ')
                          : tr('已就绪（cookies.txt）', 'Ready (cookies.txt)')}
                      </p>
                    ) : (
                      <p className="text-[var(--success)]">
                        {s.key === 'bilibili.com'
                          ? [tr('已登录', 'Signed in'), biliAccount.name, biliAccount.mid && 'UID ' + biliAccount.mid, biliAccount.vip && (biliAccount.vip_label || tr('大会员', 'VIP'))].filter(Boolean).join(' · ')
                          : [
                              s.hasProfile ? tr('已登录（持久会话）', 'Signed in (persistent)') : tr('已登录', 'Signed in'),
                              s.account || names[s.key + ':' + s.saved] || (!isWebRemote() && names[s.key + ':' + s.saved] === undefined ? tr('正在确认账号…', 'Checking account…') : ''),
                            ].filter(Boolean).join(' · ')}
                      </p>
                    )}
                    {s.key !== 'bilibili.com' && <p className="text-[var(--text-muted)]">
                      {s.source === 'cookie_file'
                        ? [s.key, tr(String(s.count) + ' 条 Cookie · 来自偏好设置导入', String(s.count) + ' cookies · from Settings')].join(' · ')
                        : [s.key, tr(String(s.count) + ' 条 Cookie', String(s.count) + ' cookies'), s.saved && new Date(s.saved * 1000).toLocaleString()].filter(Boolean).join(' · ')}
                    </p>}
                  </> : <p className="text-[var(--text-muted)]">{tr('未登录', 'Not signed in')}</p>}
                </div>
              </div>
            ))}
          </div>

          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (customSiteUrl.trim()) openSiteLogin('', customSiteUrl.trim());
            }}
            className="flex gap-2 pt-1"
          >
            <input
              type="text"
              value={customSiteUrl}
              onChange={(e) => setCustomSiteUrl(e.target.value)}
              placeholder={tr('其它网站域名或登录页 URL（如 xiaohongshu.com）', 'Other website domain or login URL (e.g. x.com)')}
              className="h-9 flex-1 rounded-xl px-3 text-[0.78125rem] outline-none"
              style={{ background: 'var(--bg-subtle)', border: '1px solid var(--border-subtle)', color: 'var(--text-primary)' }}
            />
            <button
              type="submit"
              disabled={!browserAvailable || !customSiteUrl.trim() || siteBusy}
              className="shrink-0 whitespace-nowrap rounded-xl px-3.5 text-[0.75rem] font-semibold disabled:opacity-45"
              style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
            >
              {tr('打开登录', 'Open Login')}
            </button>
          </form>
        </div>
      )}

      {/* 3. Cloud Drives (Pan) */}
      {tab === 'pan' && (
        <div className="space-y-3">
          {panQr && (
            <div className="rounded-2xl p-4 text-center" style={{ background: 'var(--bg-subtle)' }}>
              <img src={panQr.image} alt={tr('网盘扫码', 'Cloud Drive QR')} className="mx-auto h-40 w-40 rounded-xl bg-white p-2" />
              <p className="mt-2.5 text-[0.78125rem]" style={{ color: 'var(--text-secondary)' }}>
                {panQr.state === 'scanned' ? tr('已扫码，请在手机端确认', 'Scanned — confirm on your phone') : panQr.hint}
              </p>
              <button
                type="button"
                onClick={() => {
                  stopPolling();
                  setPanQr(null);
                }}
                className="mt-2 text-[0.75rem]"
                style={{ color: 'var(--text-muted)' }}
              >
                {tr('取消扫码', 'Cancel')}
              </button>
            </div>
          )}

          <div className="space-y-2">
            {panAccounts.filter((a) => a.canLogin !== false).map((acc) => (
              <div
                key={acc.provider}
                className="flex items-center justify-between gap-4 rounded-xl px-4 py-3"
                style={{ background: 'var(--bg-subtle)' }}
              >
                <div className="min-w-0 flex-1">
                  <p className="text-[0.84375rem] font-medium" style={{ color: 'var(--text-primary)' }}>
                    {tPlatform(acc.providerName || acc.provider)}
                    {acc.vip && (
                      <span
                        className="ml-2 rounded px-1.5 py-0.5 text-[0.65625rem]"
                        style={{ background: 'var(--accent-soft)', color: 'var(--accent)' }}
                      >
                        {acc.vip}
                      </span>
                    )}
                  </p>
                  <p
                    className="mt-0.5 text-[0.71875rem] leading-relaxed"
                    style={{ color: acc.loggedIn ? 'var(--success)' : 'var(--text-muted)' }}
                  >
                    {acc.loggedIn
                      ? tr(`已登录：${acc.nickname || acc.uid || '用户'}`, `Signed in: ${acc.nickname || acc.uid || 'User'}`)
                      : tr(acc.note || '未登录', 'Not signed in')}
                  </p>
                </div>
                <div className="flex shrink-0 items-center gap-1.5">
                  <button
                    type="button"
                    disabled={panBusy}
                    onClick={() => startPanQr(acc.provider)}
                    className="shrink-0 whitespace-nowrap rounded-lg px-3.5 py-1.5 text-[0.75rem] font-semibold disabled:opacity-45"
                    style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                  >
                    {acc.loggedIn ? tr('重新扫码', 'Re-scan') : tr('扫码登录', 'QR Login')}
                  </button>
                  {acc.loggedIn && (
                    <button
                      type="button"
                      onClick={() => logoutPan(acc.provider)}
                      className="shrink-0 rounded-lg p-1.5 hover:bg-[var(--bg-subtle-hover)]"
                      style={{ color: 'var(--text-muted)' }}
                      title={tr('退出', 'Sign out')}
                    >
                      <LogOut className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* 4. Telegram */}
      {tab === 'telegram' && (
        <div className="space-y-4">
          {tgStatus.loggedIn ? (
            <div className="flex items-center justify-between gap-4 rounded-2xl p-4" style={{ background: 'var(--bg-subtle)' }}>
              <div className="min-w-0 flex-1">
                <p className="truncate text-[0.875rem] font-semibold" style={{ color: 'var(--text-primary)' }}>
                  {tgStatus.user?.name || tgStatus.user?.username || tr('Telegram 已登录', 'Telegram Signed In')}
                </p>
                <p className="truncate text-[0.75rem]" style={{ color: 'var(--text-muted)' }}>
                  {tgStatus.user?.username
                    ? `@${tgStatus.user.username}`
                    : tgStatus.user?.phone || tr('可直接解析公开/私密频道与消息链接', 'Ready for public & private Telegram links')}
                </p>
              </div>
              <button
                type="button"
                onClick={async () => {
                  await panRpc('tgLogout').catch(() => {});
                  onNotify('info', tr('已退出 Telegram', 'Signed out of Telegram'));
                  onRefreshAll();
                }}
                className="flex shrink-0 items-center gap-1 whitespace-nowrap rounded-xl px-3 py-1.5 text-[0.75rem] font-medium"
                style={{ color: 'var(--danger)' }}
              >
                <LogOut className="h-3.5 w-3.5" />
                {tr('退出', 'Sign Out')}
              </button>
            </div>
          ) : (
            <div className="space-y-3">
              {!tgStatus.hasApi && (
                <div className="rounded-xl p-3.5 space-y-2.5" style={{ background: 'var(--bg-subtle)' }}>
                  <p className="text-[0.75rem] font-medium" style={{ color: 'var(--text-primary)' }}>
                    {tr('配置 Telegram API 凭据（my.telegram.org 获取）', 'Configure Telegram API credentials (from my.telegram.org)')}
                  </p>
                  <div className="grid grid-cols-2 gap-2">
                    <input
                      type="text"
                      value={tgApiId}
                      onChange={(e) => setTgApiId(e.target.value)}
                      placeholder={tr('API ID（纯数字）', 'API ID (numbers)')}
                      className="h-8 rounded-lg px-2.5 text-[0.75rem] outline-none"
                      style={{ background: 'var(--bg-surface-solid)', border: '1px solid var(--border-subtle)', color: 'var(--text-primary)' }}
                    />
                    <input
                      type="password"
                      value={tgApiHash}
                      onChange={(e) => setTgApiHash(e.target.value)}
                      placeholder="API Hash"
                      className="h-8 rounded-lg px-2.5 text-[0.75rem] outline-none"
                      style={{ background: 'var(--bg-surface-solid)', border: '1px solid var(--border-subtle)', color: 'var(--text-primary)' }}
                    />
                  </div>
                  <button
                    type="button"
                    disabled={tgBusy || !tgApiId || !tgApiHash}
                    onClick={saveTgApi}
                    className="rounded-lg px-3 py-1 text-[0.75rem] font-semibold disabled:opacity-45"
                    style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                  >
                    {tr('保存 API 配置', 'Save API Keys')}
                  </button>
                </div>
              )}

              {tgLogin?.stage === 'qr' && tgLogin.qrImage ? (
                <div className="text-center space-y-2.5 py-2">
                  <img src={tgLogin.qrImage} alt="Telegram QR" className="mx-auto h-44 w-44 rounded-2xl bg-white p-2" />
                  <p className="text-[0.75rem]" style={{ color: 'var(--text-secondary)' }}>
                    {tr('打开手机 Telegram → 设置 → 设备 → 链接桌面设备 扫码登录', 'Open Telegram on phone → Settings → Devices → Link Desktop Device')}
                  </p>
                </div>
              ) : tgLogin?.stage === 'code' ? (
                <div className="flex gap-2">
                  <input
                    type="text"
                    value={tgCode}
                    onChange={(e) => setTgCode(e.target.value)}
                    placeholder={tr('输入收到的登录验证码', 'Enter verification code')}
                    className="h-9 flex-1 rounded-xl px-3 text-[0.8125rem] outline-none"
                    style={{ background: 'var(--bg-subtle)', border: '1px solid var(--border-strong)', color: 'var(--text-primary)' }}
                  />
                  <button
                    type="button"
                    disabled={tgBusy || !tgCode.trim()}
                    onClick={submitTgCode}
                    className="rounded-xl px-4 text-[0.78125rem] font-semibold"
                    style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                  >
                    {tr('验证', 'Verify')}
                  </button>
                </div>
              ) : tgLogin?.stage === 'password' ? (
                <div className="space-y-2">
                  <p className="text-[0.75rem]" style={{ color: 'var(--text-secondary)' }}>
                    {tr('请输入两步验证密码', 'Enter 2FA password')}{tgLogin.hint ? tr(`（提示：${tgLogin.hint}）`, ` (Hint: ${tgLogin.hint})`) : ''}
                  </p>
                  <div className="flex gap-2">
                    <input
                      type="password"
                      value={tgPwd}
                      onChange={(e) => setTgPwd(e.target.value)}
                      placeholder={tr('两步验证密码', '2FA password')}
                      className="h-9 flex-1 rounded-xl px-3 text-[0.8125rem] outline-none"
                      style={{ background: 'var(--bg-subtle)', border: '1px solid var(--border-strong)', color: 'var(--text-primary)' }}
                    />
                    <button
                      type="button"
                      disabled={tgBusy || !tgPwd}
                      onClick={submitTgPassword}
                      className="rounded-xl px-4 text-[0.78125rem] font-semibold"
                      style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                    >
                      {tr('确认', 'Confirm')}
                    </button>
                  </div>
                </div>
              ) : (
                <div className="space-y-3">
                  <div className="flex items-center gap-2">
                    <button
                      type="button"
                      disabled={!tgStatus.hasApi || tgBusy}
                      onClick={startTgQr}
                      className="flex items-center gap-1.5 rounded-xl px-4 py-2 text-[0.78125rem] font-semibold disabled:opacity-45"
                      style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                    >
                      <QrCode className="h-3.5 w-3.5" />
                      {tr('扫码登录 Telegram', 'QR Sign In')}
                    </button>
                  </div>
                  <div className="flex gap-2">
                    <input
                      type="text"
                      value={tgPhone}
                      onChange={(e) => setTgPhone(e.target.value)}
                      placeholder={tr('或输入带区号手机号（如 +8613800138000）', 'Or phone with country code (e.g. +14155551234)')}
                      className="h-9 flex-1 rounded-xl px-3 text-[0.78125rem] outline-none"
                      style={{ background: 'var(--bg-subtle)', border: '1px solid var(--border-subtle)', color: 'var(--text-primary)' }}
                    />
                    <button
                      type="button"
                      disabled={!tgStatus.hasApi || tgBusy || !tgPhone.trim()}
                      onClick={sendTgCode}
                      className="shrink-0 whitespace-nowrap rounded-xl px-3.5 text-[0.75rem] font-medium hover:bg-[var(--bg-subtle-hover)] disabled:opacity-45"
                      style={{ background: 'var(--bg-subtle)', color: 'var(--text-primary)' }}
                    >
                      {tr('发验证码', 'Send Code')}
                    </button>
                  </div>
                </div>
              )}
            </div>
          )}
        </div>
      )}

      {/* 5. Cloud Sync (Google Drive / Quark Drive / rclone) */}
      {tab === 'gdrive' && (() => {
        const quarkInfo = cloudStatus?.quark;
        const quarkPan = panAccounts.find((a) => a.provider === 'quark');
        const quarkConnected = Boolean(quarkInfo?.connected || quarkPan?.loggedIn);
        const quarkNick = quarkInfo?.nickname || quarkPan?.nickname || quarkInfo?.uid || quarkPan?.uid || '';
        const quarkVip = quarkInfo?.vip || quarkPan?.vip || '';
        const rcloneInfo = cloudStatus?.rclone;
        const rcloneRemotes = rcloneInfo?.remotes || [];

        const providerCards: Array<{
          id: 'gdrive' | 'quark' | 'rclone';
          title: string;
          sub: string;
          ready: boolean;
        }> = [
          {
            id: 'gdrive',
            title: 'Google Drive',
            sub: tr('内置 OAuth · 单文件归档', 'Built-in OAuth · Single file'),
            ready: Boolean(gdrive.connected),
          },
          {
            id: 'quark',
            title: tr('夸克网盘', 'Quark Drive'),
            sub: tr('内置秒传 · 复用扫码 · 支持目录', 'Built-in · Rapid upload · Folders'),
            ready: quarkConnected,
          },
          {
            id: 'rclone',
            title: 'rclone',
            sub: tr('70+ 云盘 / S3 / WebDAV / NAS', '70+ clouds / S3 / WebDAV / NAS'),
            ready: Boolean(rcloneInfo?.ready),
          },
        ];

        const readySelectedCount = providerCards.filter(
          (c) => selectedCloudProviders.includes(c.id) && c.ready,
        ).length;

        return (
          <div className="space-y-3.5">
            {webRemote && (
              <p
                className="rounded-xl px-3 py-2 text-[0.75rem]"
                style={{ background: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}
              >
                {tr(
                  '远程网页端仅支持查看云端归档状态与发起上传；开关、目标勾选、OAuth 授权和路径设置需在桌面端或主机配置。',
                  'Remote Web view is read-only for cloud sync config. Change switches, targets, OAuth, or host paths on desktop.',
                )}
              </p>
            )}

            {/* Master Auto-Archive Switch + Keep Local Switch */}
            <div
              className="space-y-2 rounded-2xl p-3.5"
              style={{
                background: 'var(--bg-subtle)',
                border: `1px solid ${effectiveCloudEnabled ? 'var(--border-accent)' : 'var(--border-subtle)'}`,
              }}
            >
              <div className="flex items-center justify-between gap-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <p className="text-[0.84375rem] font-semibold" style={{ color: 'var(--text-primary)' }}>
                      {tr('下载完成后自动云端归档', 'Auto-archive completed downloads to cloud')}
                    </p>
                    <span
                      className="rounded-full px-2 py-0.5 text-[0.6875rem] font-medium"
                      style={{
                        background: !effectiveCloudEnabled
                          ? 'var(--bg-surface-solid)'
                          : readySelectedCount > 0
                            ? 'var(--success-soft)'
                            : 'var(--warning-soft)',
                        color: !effectiveCloudEnabled
                          ? 'var(--text-muted)'
                          : readySelectedCount > 0
                            ? 'var(--success)'
                            : 'var(--warning)',
                      }}
                    >
                      {!effectiveCloudEnabled
                        ? tr('已关闭', 'Off')
                        : readySelectedCount > 0
                          ? tr(`已开启 · ${readySelectedCount} 个目标就绪`, `On · ${readySelectedCount} ready`)
                          : tr('已开启 · 请勾选并配置目标', 'On · Configure a target')}
                    </span>
                  </div>
                  <p className="mt-0.5 text-[0.71875rem]" style={{ color: 'var(--text-muted)' }}>
                    {tr(
                      '开启后，视频、图文、网盘、BT 与 Telegram 下载完成将自动同步至下方所有已勾选且就绪的目标',
                      'When on, completed videos, posts, cloud drives, torrents & Telegram files upload to all checked ready targets below.',
                    )}
                  </p>
                </div>
                <button
                  type="button"
                  role="switch"
                  aria-label={tr('开启自动云端归档', 'Toggle automatic cloud archiving')}
                  aria-checked={effectiveCloudEnabled}
                  disabled={webRemote || cloudBusy}
                  onClick={() => void handleToggleCloudMaster({ cloud_upload: !effectiveCloudEnabled })}
                  className="relative flex h-6 w-11 shrink-0 items-center rounded-full transition-colors disabled:opacity-50"
                  style={{ background: effectiveCloudEnabled ? 'var(--accent)' : 'var(--border-strong)' }}
                >
                  <span
                    className="block h-5 w-5 rounded-full bg-white shadow transition-transform"
                    style={{ transform: effectiveCloudEnabled ? 'translateX(22px)' : 'translateX(2px)' }}
                  />
                </button>
              </div>

              <div
                className="flex items-center justify-between gap-3 pt-2"
                style={{ borderTop: '1px solid var(--border-subtle)' }}
              >
                <div className="min-w-0 flex-1">
                  <p className="text-[0.78125rem] font-medium" style={{ color: 'var(--text-primary)' }}>
                    {tr('上传成功后保留本地文件', 'Keep local copy after cloud upload')}
                  </p>
                  <p className="text-[0.6875rem]" style={{ color: 'var(--text-muted)' }}>
                    {selectedCloudProviders.length > 1
                      ? tr(
                          '关闭后，仅在所有勾选目标全部上传成功后才移入废纸篓（任一失败将安全保留本地文件）',
                          'When off, local files move to Trash only after ALL selected targets succeed.',
                        )
                      : tr(
                          '关闭后，云端上传成功即自动移入废纸篓以释放磁盘空间',
                          'When off, moves local files to Trash once cloud upload succeeds.',
                        )}
                  </p>
                </div>
                <button
                  type="button"
                  role="switch"
                  aria-label={tr('上传成功后保留本地文件', 'Keep local copy after upload')}
                  aria-checked={effectiveCloudKeepLocal}
                  disabled={webRemote || cloudBusy}
                  onClick={() => void handleToggleCloudMaster({ cloud_keep_local: !effectiveCloudKeepLocal })}
                  className="relative h-5 w-9 shrink-0 rounded-full transition-colors disabled:opacity-50"
                  style={{ background: effectiveCloudKeepLocal ? 'var(--accent)' : 'var(--border-strong)' }}
                >
                  <span
                    className="block h-3.5 w-3.5 rounded-full bg-white shadow-sm transition-transform"
                    style={{ transform: effectiveCloudKeepLocal ? 'translateX(19px)' : 'translateX(3px)' }}
                  />
                </button>
              </div>
            </div>

            {/* 3-way Multi-Select Cloud Destination Selector */}
            <div>
              <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                <p className="text-[0.75rem] font-medium" style={{ color: 'var(--text-secondary)' }}>
                  {tr('云端归档目标（支持多选，勾选参与归档，点击卡片查看配置）', 'Cloud Destinations (multi-select checkboxes to archive, click card to configure)')}
                </p>
                <span className="text-[0.6875rem] font-medium" style={{ color: selectedCloudProviders.length > 0 ? 'var(--accent)' : 'var(--text-muted)' }}>
                  {selectedCloudProviders.length > 0
                    ? tr(`已选 ${selectedCloudProviders.length} 个目标`, `${selectedCloudProviders.length} selected`)
                    : tr('未选择目标', 'None selected')}
                </span>
              </div>
              <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
                {providerCards.map((item) => {
                  const checked = selectedCloudProviders.includes(item.id);
                  const inspecting = inspectCloud === item.id;
                  return (
                    <div
                      key={item.id}
                      role="button"
                      tabIndex={0}
                      onClick={() => setInspectCloud(item.id)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault();
                          setInspectCloud(item.id);
                        }
                      }}
                      className="flex cursor-pointer flex-col items-start gap-1.5 rounded-xl px-3.5 py-2.5 text-left transition-all"
                      style={{
                        background: checked ? 'var(--accent-soft)' : 'var(--bg-subtle)',
                        border: `1.5px solid ${
                          inspecting
                            ? 'var(--accent)'
                            : checked
                              ? 'var(--border-accent)'
                              : 'transparent'
                        }`,
                      }}
                    >
                      <div className="flex w-full items-center justify-between gap-2">
                        <label
                          className="flex cursor-pointer items-center gap-2"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <input
                            type="checkbox"
                            checked={checked}
                            disabled={webRemote || cloudBusy}
                            aria-label={tr(`勾选 ${item.title} 作为云端归档目标`, `Include ${item.title} as cloud archive target`)}
                            onChange={() => void handleToggleCloudProvider(item.id)}
                            className="h-3.5 w-3.5 cursor-pointer rounded accent-[var(--accent)] disabled:cursor-default"
                          />
                          <span
                            className="text-[0.8125rem] font-semibold"
                            style={{ color: checked || inspecting ? 'var(--accent)' : 'var(--text-primary)' }}
                          >
                            {item.title}
                          </span>
                        </label>
                        <span
                          className="rounded-full px-1.5 py-0.5 text-[0.65625rem] font-medium"
                          style={{
                            background: item.ready ? 'var(--success-soft)' : 'var(--bg-surface-solid)',
                            color: item.ready ? 'var(--success)' : 'var(--text-muted)',
                          }}
                        >
                          {item.ready ? tr('就绪', 'Ready') : tr('未就绪', 'Setup')}
                        </span>
                      </div>
                      <span className="text-[0.6875rem] leading-snug" style={{ color: 'var(--text-muted)' }}>
                        {item.sub}
                      </span>
                    </div>
                  );
                })}
              </div>
            </div>

            {/* Panel A: Google Drive */}
            {inspectCloud === 'gdrive' && (
              <div className="space-y-3">
                {gdrive.connected ? (
                  <div className="flex items-center justify-between gap-4 rounded-2xl p-4" style={{ background: 'var(--bg-subtle)' }}>
                    <div className="flex min-w-0 flex-1 items-center gap-3">
                      <CheckCircle2 className="h-5 w-5 shrink-0" style={{ color: 'var(--success)' }} />
                      <div className="min-w-0 flex-1">
                        <p className="text-[0.84375rem] font-semibold" style={{ color: 'var(--text-primary)' }}>
                          {tr('已连接 Google Drive', 'Connected to Google Drive')}
                        </p>
                        <p className="truncate text-[0.75rem]" style={{ color: 'var(--text-muted)' }}>
                          {gdrive.email || tr('已授权自动归档上传', 'Authorized for auto-upload')}
                        </p>
                      </div>
                    </div>
                    {!webRemote && (
                      <button
                        type="button"
                        onClick={async () => {
                          await mediaRpc('gdriveDisconnect').catch(() => {});
                          onNotify('info', tr('已断开 Google Drive', 'Disconnected Google Drive'));
                          onRefreshAll();
                        }}
                        className="shrink-0 whitespace-nowrap rounded-xl px-3 py-1.5 text-[0.75rem] font-medium"
                        style={{ color: 'var(--danger)' }}
                      >
                        {tr('断开连接', 'Disconnect')}
                      </button>
                    )}
                  </div>
                ) : (
                  <div className="space-y-3 rounded-2xl p-5 text-center" style={{ background: 'var(--bg-subtle)' }}>
                    <p className="text-[0.8125rem]" style={{ color: 'var(--text-secondary)' }}>
                      {tr(
                        '连接个人 Google Drive 后，下载完成的视频与网盘文件可自动归档上传至云端',
                        'Connect your Google Drive to automatically archive completed downloads to the cloud.',
                      )}
                    </p>
                    {!webRemote && (
                      <div className="flex flex-wrap justify-center gap-2.5">
                        <button
                          type="button"
                          disabled={gdBusy}
                          onClick={handleImportGdrive}
                          className="flex items-center gap-1.5 rounded-xl px-3.5 py-2 text-[0.75rem] font-medium"
                          style={{ background: 'var(--bg-surface-solid)', border: '1px solid var(--border-subtle)', color: 'var(--text-primary)' }}
                        >
                          <Upload className="h-3.5 w-3.5" />
                          {tr('导入 OAuth 密钥 JSON', 'Import OAuth JSON')}
                        </button>
                        <button
                          type="button"
                          disabled={gdBusy || !gdrive.available}
                          onClick={handleConnectGdrive}
                          className="flex items-center gap-1.5 rounded-xl px-4 py-2 text-[0.75rem] font-semibold disabled:opacity-45"
                          style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                        >
                          {gdBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
                          {tr('浏览器授权连接', 'Authorize in Browser')}
                        </button>
                      </div>
                    )}
                  </div>
                )}
              </div>
            )}

            {/* Panel B: Quark Cloud Drive */}
            {inspectCloud === 'quark' && (
              <div className="space-y-3 rounded-2xl p-4" style={{ background: 'var(--bg-subtle)' }}>
                <div className="flex items-center justify-between gap-3">
                  <div className="flex min-w-0 flex-1 items-center gap-3">
                    {quarkConnected ? (
                      <CheckCircle2 className="h-5 w-5 shrink-0" style={{ color: 'var(--success)' }} />
                    ) : (
                      <HardDrive className="h-5 w-5 shrink-0" style={{ color: 'var(--text-muted)' }} />
                    )}
                    <div className="min-w-0 flex-1">
                      <p className="text-[0.84375rem] font-semibold" style={{ color: 'var(--text-primary)' }}>
                        {quarkConnected
                          ? tr('夸克网盘已登录，可直接归档上传', 'Quark Drive signed in & ready')
                          : tr('尚未登录夸克网盘', 'Quark Drive not signed in')}
                        {quarkVip && (
                          <span
                            className="ml-2 rounded px-1.5 py-0.5 text-[0.65625rem]"
                            style={{ background: 'var(--accent-soft)', color: 'var(--accent)' }}
                          >
                            {quarkVip}
                          </span>
                        )}
                      </p>
                      <p className="truncate text-[0.75rem]" style={{ color: 'var(--text-muted)' }}>
                        {quarkConnected
                          ? [quarkNick, tr('复用网盘扫码凭据 · 支持秒传与整包目录上传', 'Reuses QR login · Rapid upload & folder archive')]
                              .filter(Boolean)
                              .join(' · ')
                          : tr('直接复用「网盘」页中的夸克扫码账号，无需重复配置 API', 'Reuses your Quark QR sign-in from the Cloud Drives tab')}
                      </p>
                    </div>
                  </div>
                  {!quarkConnected && (
                    <button
                      type="button"
                      onClick={() => setTab('pan')}
                      className="shrink-0 whitespace-nowrap rounded-xl px-3.5 py-1.5 text-[0.75rem] font-semibold"
                      style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                    >
                      {tr('去扫码登录', 'Sign In')}
                    </button>
                  )}
                </div>

                <div className="flex flex-wrap items-end gap-2 pt-1">
                  <div className="min-w-[200px] flex-1">
                    <label
                      htmlFor="sift-quark-base-path"
                      className="mb-1 block text-[0.71875rem]"
                      style={{ color: 'var(--text-secondary)' }}
                    >
                      {tr('夸克网盘保存根目录', 'Quark Root Archive Folder')}
                    </label>
                    <input
                      id="sift-quark-base-path"
                      type="text"
                      disabled={webRemote}
                      value={quarkBaseDraft}
                      onChange={(e) => setQuarkBaseDraft(e.target.value)}
                      placeholder="Sift"
                      className="h-9 w-full rounded-xl px-3 text-[0.78125rem] outline-none disabled:opacity-60"
                      style={{ background: 'var(--bg-surface-solid)', border: '1px solid var(--border-subtle)', color: 'var(--text-primary)' }}
                    />
                  </div>
                  {!webRemote && (
                    <button
                      type="button"
                      disabled={cloudBusy}
                      onClick={() => void handleSaveQuarkCloud()}
                      className="h-9 shrink-0 rounded-xl px-4 text-[0.75rem] font-semibold disabled:opacity-45"
                      style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                    >
                      {tr('保存目录', 'Save')}
                    </button>
                  )}
                </div>
                <p className="text-[0.6875rem] leading-relaxed" style={{ color: 'var(--text-muted)' }}>
                  {tr(
                    '上传文件将按「根目录 / 平台」自动分目录整理；图文与多文件任务将完整保留文件夹结构，并遵循全局限速设置。',
                    'Uploads are organized under Root / Platform. Multi-file galleries and bundles preserve their folder structure and respect speed limits.',
                  )}
                </p>
              </div>
            )}

            {/* Panel C: rclone */}
            {inspectCloud === 'rclone' && (
              <div className="space-y-3 rounded-2xl p-4" style={{ background: 'var(--bg-subtle)' }}>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <p className="text-[0.84375rem] font-semibold" style={{ color: 'var(--text-primary)' }}>
                        {rcloneInfo?.available
                          ? tr('已检测到本机 rclone', 'rclone detected')
                          : tr('未检测到 rclone', 'rclone not found')}
                      </p>
                      {rcloneInfo?.version && (
                        <span
                          className="rounded-md px-1.5 py-0.5 text-[0.6875rem] font-medium"
                          style={{ background: 'var(--success-soft)', color: 'var(--success)' }}
                        >
                          {rcloneInfo.version}
                        </span>
                      )}
                    </div>
                    <p className="mt-0.5 text-[0.71875rem]" style={{ color: rcloneInfo?.available ? 'var(--text-muted)' : 'var(--warning)' }}>
                      {rcloneInfo?.available
                        ? rcloneInfo.error ||
                          tr(
                            `已发现 ${rcloneRemotes.length} 个 remote，支持整包文件夹归档、代理穿透与全局限速`,
                            `${rcloneRemotes.length} remote(s) discovered · Supports folder archiving, proxy & speed limit`,
                          )
                        : tr(
                            '请先安装 rclone（macOS: brew install rclone · Windows: winget install Rclone.Rclone · 或访问 rclone.org），并用 rclone config 配置目标。',
                            'Install rclone (brew install rclone / winget install Rclone.Rclone / rclone.org) and configure a remote with rclone config.',
                          )}
                    </p>
                  </div>
                  <button
                    type="button"
                    disabled={rcloneRefreshing}
                    onClick={() => void handleRefreshRclone()}
                    className="flex h-8 shrink-0 items-center gap-1.5 rounded-xl px-3 text-[0.75rem] font-medium hover:bg-[var(--bg-subtle-hover)] disabled:opacity-50"
                    style={{ background: 'var(--bg-surface-solid)', border: '1px solid var(--border-subtle)', color: 'var(--text-primary)' }}
                  >
                    <RefreshCw className={`h-3.5 w-3.5 ${rcloneRefreshing ? 'animate-spin' : ''}`} />
                    {tr('重新检测', 'Rescan')}
                  </button>
                </div>

                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                  <div>
                    <label
                      htmlFor="sift-rclone-remote"
                      className="mb-1 block text-[0.71875rem]"
                      style={{ color: 'var(--text-secondary)' }}
                    >
                      {tr('目标 Remote', 'Target Remote')}
                    </label>
                    {rcloneRemotes.length > 0 ? (
                      <select
                        id="sift-rclone-remote"
                        disabled={webRemote}
                        value={rcloneRemoteDraft}
                        onChange={(e) => setRcloneRemoteDraft(e.target.value)}
                        className="h-9 w-full rounded-xl px-2.5 text-[0.78125rem] outline-none disabled:opacity-60"
                        style={{ color: 'var(--text-primary)' }}
                      >
                        <option value="">{tr('请选择一个 remote…', 'Select a remote…')}</option>
                        {rcloneRemotes.map((rem) => (
                          <option key={rem.name} value={rem.name}>
                            {rem.type ? `${rem.name} (${rem.type})` : rem.name}
                          </option>
                        ))}
                        {rcloneRemoteDraft && !rcloneRemotes.some((r) => r.name === rcloneRemoteDraft) && (
                          <option value={rcloneRemoteDraft}>{rcloneRemoteDraft}</option>
                        )}
                      </select>
                    ) : (
                      <input
                        id="sift-rclone-remote"
                        type="text"
                        disabled={webRemote}
                        value={rcloneRemoteDraft}
                        onChange={(e) => setRcloneRemoteDraft(e.target.value)}
                        placeholder={tr('填写 remote 名称（如 r2、nas、onedrive）', 'Remote name (e.g. r2, nas, onedrive)')}
                        className="h-9 w-full rounded-xl px-3 text-[0.78125rem] outline-none disabled:opacity-60"
                        style={{ background: 'var(--bg-surface-solid)', border: '1px solid var(--border-subtle)', color: 'var(--text-primary)' }}
                      />
                    )}
                  </div>
                  <div>
                    <label
                      htmlFor="sift-rclone-base"
                      className="mb-1 block text-[0.71875rem]"
                      style={{ color: 'var(--text-secondary)' }}
                    >
                      {tr('远端保存目录', 'Remote Base Path')}
                    </label>
                    <input
                      id="sift-rclone-base"
                      type="text"
                      disabled={webRemote}
                      value={rcloneBaseDraft}
                      onChange={(e) => setRcloneBaseDraft(e.target.value)}
                      placeholder="Sift"
                      className="h-9 w-full rounded-xl px-3 text-[0.78125rem] outline-none disabled:opacity-60"
                      style={{ background: 'var(--bg-surface-solid)', border: '1px solid var(--border-subtle)', color: 'var(--text-primary)' }}
                    />
                  </div>
                </div>

                {!webRemote && (
                  <details className="rounded-xl px-3 py-2" style={{ background: 'var(--bg-surface-solid)', border: '1px solid var(--border-subtle)' }}>
                    <summary className="cursor-pointer select-none text-[0.75rem] font-medium" style={{ color: 'var(--text-secondary)' }}>
                      {tr('高级路径配置（可选：自定义 rclone 程序或 rclone.conf）', 'Advanced paths (optional custom binary / rclone.conf)')}
                    </summary>
                    <div className="mt-2.5 space-y-2">
                      <div>
                        <label className="mb-1 block text-[0.6875rem]" style={{ color: 'var(--text-muted)' }}>
                          {tr('自定义 rclone 可执行文件绝对路径（留空自动查找 PATH）', 'Custom rclone executable path (blank = PATH)')}
                        </label>
                        <div className="flex gap-1.5">
                          <input
                            type="text"
                            value={rcloneBinDraft}
                            onChange={(e) => setRcloneBinDraft(e.target.value)}
                            placeholder={rcloneInfo?.binPath || '/opt/homebrew/bin/rclone'}
                            className="h-8 flex-1 rounded-lg px-2.5 font-mono text-[0.71875rem] outline-none"
                            style={{ background: 'var(--bg-subtle)', border: '1px solid var(--border-subtle)', color: 'var(--text-primary)' }}
                          />
                          <button
                            type="button"
                            onClick={async () => {
                              const p = await pickFile(tr('选择 rclone 可执行文件', 'Select rclone binary'), []);
                              if (p) setRcloneBinDraft(p);
                            }}
                            className="flex h-8 items-center gap-1 rounded-lg px-2.5 text-[0.71875rem]"
                            style={{ background: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}
                          >
                            <FolderOpen className="h-3.5 w-3.5" />
                            {tr('选择', 'Browse')}
                          </button>
                        </div>
                      </div>
                      <div>
                        <label className="mb-1 block text-[0.6875rem]" style={{ color: 'var(--text-muted)' }}>
                          {tr('自定义 rclone.conf 路径（留空使用默认配置）', 'Custom rclone.conf path (blank = default)')}
                        </label>
                        <div className="flex gap-1.5">
                          <input
                            type="text"
                            value={rcloneConfigDraft}
                            onChange={(e) => setRcloneConfigDraft(e.target.value)}
                            placeholder="~/.config/rclone/rclone.conf"
                            className="h-8 flex-1 rounded-lg px-2.5 font-mono text-[0.71875rem] outline-none"
                            style={{ background: 'var(--bg-subtle)', border: '1px solid var(--border-subtle)', color: 'var(--text-primary)' }}
                          />
                          <button
                            type="button"
                            onClick={async () => {
                              const p = await pickFile(tr('选择 rclone.conf', 'Select rclone.conf'), [
                                { name: 'Config', extensions: ['conf', 'ini', 'cfg'] },
                              ]);
                              if (p) setRcloneConfigDraft(p);
                            }}
                            className="flex h-8 items-center gap-1 rounded-lg px-2.5 text-[0.71875rem]"
                            style={{ background: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}
                          >
                            <FolderOpen className="h-3.5 w-3.5" />
                            {tr('选择', 'Browse')}
                          </button>
                        </div>
                      </div>
                    </div>
                  </details>
                )}

                <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
                  <div className="flex flex-wrap items-center gap-2">
                    {!webRemote && (
                      <button
                        type="button"
                        disabled={cloudBusy}
                        onClick={() => void handleSaveRclone(false)}
                        className="h-8 rounded-xl px-3.5 text-[0.75rem] font-semibold disabled:opacity-45"
                        style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                      >
                        {tr('保存配置', 'Save')}
                      </button>
                    )}
                    <button
                      type="button"
                      disabled={rcloneTesting || cloudBusy || !rcloneRemoteDraft.trim()}
                      onClick={() => void handleTestRclone()}
                      className="flex h-8 items-center gap-1.5 rounded-xl px-3.5 text-[0.75rem] font-medium hover:bg-[var(--bg-subtle-hover)] disabled:opacity-45"
                      style={{ background: 'var(--bg-surface-solid)', border: '1px solid var(--border-subtle)', color: 'var(--text-primary)' }}
                    >
                      {rcloneTesting ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Cloud className="h-3.5 w-3.5" />}
                      {tr('测试连接', 'Test Connection')}
                    </button>
                  </div>
                  {rcloneTestRes && (
                    <span
                      className="text-[0.71875rem] font-medium"
                      style={{ color: rcloneTestRes.ok ? 'var(--success)' : 'var(--danger)' }}
                    >
                      {rcloneTestRes.message}
                      {rcloneTestRes.ok && rcloneTestRes.latencyMs ? ` · ${rcloneTestRes.latencyMs}ms` : ''}
                    </span>
                  )}
                </div>
              </div>
            )}
          </div>
        );
      })()}
    </ModalDialog>
  );
};
