import { extract } from './links.mjs';
import { message, tr } from './messages.js';

chrome.runtime.onInstalled.addListener(() => {
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({ id: 'link', title: tr('发送此链接到 Sift', 'Send link to Sift'), contexts: ['link'] });
    chrome.contextMenus.create({ id: 'selection', title: tr('发送所选链接到 Sift', 'Send selected links to Sift'), contexts: ['selection'] });
  });
});

const browser = navigator.userAgent.includes('Edg/') ? 'edge' : 'chrome';
const encode = text => new TextEncoder().encode(text);

async function request(path, body, secret) {
  const proof = crypto.randomUUID();
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const salt = crypto.getRandomValues(new Uint8Array(path === 'pair' ? 16 : 0));
  // A pairing code is short-lived and low entropy. Never transmit it, even on loopback.
  let key;
  if (path === 'pair') {
    const password = await crypto.subtle.importKey('raw', encode(secret), 'PBKDF2', false, ['deriveKey']);
    key = await crypto.subtle.deriveKey({ name: 'PBKDF2', hash: 'SHA-256', iterations: 600000, salt },
      password, { name: 'AES-GCM', length: 256 }, false, ['encrypt']);
  } else {
    key = await crypto.subtle.importKey('raw', await crypto.subtle.digest('SHA-256', encode(secret)), 'AES-GCM', false, ['encrypt']);
  }
  const additionalData = encode(location.origin + '/' + browser + '/' + path);
  const data = await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData }, key,
    encode(JSON.stringify({ ...body, proof, time: Date.now() })));
  if (data.byteLength > 98000) throw new Error('size');
  let binary = String.fromCharCode(...salt, ...iv);
  const bytes = new Uint8Array(data);
  for (let i = 0; i < bytes.length; i += 16384) binary += String.fromCharCode(...bytes.subarray(i, i + 16384));
  const res = await fetch('http://127.0.0.1:17879/' + path, {
    method: 'POST', credentials: 'omit', redirect: 'error', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ browser, data: btoa(binary) }), signal: AbortSignal.timeout(5000),
  }).catch(err => { throw new Error(err.name === 'TimeoutError' ? 'timeout' : 'offline'); });
  if (!res.ok) throw new Error(({ 401: 'revoked', 403: path === 'pair' ? 'code' : 'version', 409: 'handled', 413: 'size', 422: 'unsupported', 429: 'busy' })[res.status] || 'failed');
  if (res.headers.get('X-Sift-Proof') !== proof) throw new Error('version');
  return res.json();
}

async function run({ action, value, title }) {
  if (action === 'pair') {
    const token = crypto.randomUUID();
    await request('pair', { token }, value.trim());
    await chrome.storage.local.set({ token });
    await chrome.storage.session.clear();
    return { status: 'paired' };
  }
  const { token } = await chrome.storage.local.get('token');
  if (!token) throw new Error('unpaired');
  if (action === 'status') {
    await request('status', {}, token);
    return { status: 'paired' };
  }

  const { urls, invalid } = extract(value, action === 'selection');
  // Keep only a digest and id for retries across service worker suspension.
  const digest = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', encode(JSON.stringify(urls))))).join('.');
  const { retries = [] } = await chrome.storage.session.get('retries');
  const active = retries.filter(item => item.until > Date.now());
  const id = active.find(item => item.digest === digest)?.id || crypto.randomUUID();
  const entries = active.filter(item => item.id !== id).slice(-19);
  const remember = ms => chrome.storage.session.set({ retries: [...entries, { digest, id, until: Date.now() + ms }] });
  await remember(120000);

  const payload = { id, urls };
  const cleanTitle = typeof title === 'string' ? title.trim().slice(0, 200) : '';
  if (cleanTitle && urls.length === 1) payload.titles = { [urls[0]]: cleanTitle };

  const { accepted } = await request('links', payload, token);
  if (!(accepted > 0 && accepted <= urls.length)) throw new Error('failed');
  await remember(3000);
  return { status: 'delivered', count: accepted, invalid: invalid + urls.length - accepted };
}

let queue = Promise.resolve();
function deliver(input) {
  queue = queue.then(async () => {
    const result = await run(input).catch(err => ({ status: err.message }));
    if (input.action !== 'status') {
      const ok = ['paired', 'delivered'].includes(result.status);
      await chrome.storage.session.set({ result, resultAt: Date.now() });
      await chrome.action.setBadgeBackgroundColor({ color: ok ? '#275db0' : '#b13939' });
      await chrome.action.setBadgeText({ text: ok ? '✓' : '!' });
      await chrome.action.setTitle({ title: message(result) });
    }
    return result;
  }).catch(() => ({ status: 'failed' }));
  return queue;
}

chrome.contextMenus.onClicked.addListener(info => {
  const selection = info.menuItemId === 'selection';
  void deliver({ action: selection ? 'selection' : 'link', value: selection ? info.selectionText : info.linkUrl });
});

chrome.commands?.onCommand.addListener(async command => {
  if (command !== 'send-current-tab') return;
  const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
  await deliver({ action: 'send', value: tab?.url, title: tab?.title });
});

chrome.runtime.onMessage.addListener((input, sender, respond) => {
  if (sender.url?.split('?')[0] !== chrome.runtime.getURL('popup.html')) return;
  deliver(input).then(respond);
  return true;
});
