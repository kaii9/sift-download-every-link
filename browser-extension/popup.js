import { message, tr } from './messages.js';

const $ = selector => document.querySelector(selector);
document.documentElement.lang = chrome.i18n.getUILanguage();
$('#send').textContent = tr('发送当前页面到 Sift', 'Send current page to Sift');
$('#settings').textContent = tr('与桌面端配对', 'Pair with desktop');
$('#pair').textContent = tr('配对', 'Pair');
$('input').placeholder = tr('8 位配对码', '8-digit code');
$('#hint').textContent = tr('打开 Sift → 偏好设置 → 网络与手机访问 → 浏览器扩展，开启接收并生成配对码。', 'In Sift → Settings → Network & Remote → Browser extension, enable receiving and create a code.');
$('input').setAttribute('aria-label', $('input').placeholder);

let submitted = false;
let currentTab = null;

function connected(status) {
  const paired = ['paired', 'delivered', 'handled'].includes(status);
  $('#state').textContent = paired ? message({ status: 'paired' }) : tr('未连接', 'Disconnected');
  $('details').open = ['revoked', 'unpaired', 'code'].includes(status);
  $('#send').disabled = !paired && $('details').open;
}

async function submit(action, value, title) {
  submitted = true;
  $('#' + action).disabled = true;
  $('#result').textContent = tr('正在连接…', 'Connecting…');
  try {
    const response = await chrome.runtime.sendMessage({ action, value, title });
    $('#result').textContent = message(response);
    $('#' + action).disabled = false;
    if (response.status === 'paired') $('input').value = '';
    if (['paired', 'delivered', 'revoked', 'unpaired', 'offline', 'timeout', 'version'].includes(response.status)) connected(response.status);
  } catch {
    $('#' + action).disabled = false;
    $('#result').textContent = message({ status: 'failed' });
  }
}

$('#send').onclick = async () => {
  const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
  await submit('send', tab?.url, tab?.title);
};

$('form').onsubmit = e => {
  e.preventDefault();
  void submit('pair', $('input').value);
};

const [tabs, initial, session] = await Promise.all([
  chrome.tabs.query({ active: true, currentWindow: true }),
  chrome.runtime.sendMessage({ action: 'status' }),
  chrome.storage.session.get(['result', 'resultAt']),
]);
currentTab = tabs?.[0] || null;
if (currentTab?.title) {
  $('#page').textContent = currentTab.title;
  $('#page').title = currentTab.url || currentTab.title;
  $('#page').hidden = false;
}
if (!submitted) {
  connected(initial.status);
  const recent = session.result && session.result.status !== 'paired' && Date.now() - session.resultAt < 120000;
  $('#result').textContent = initial.status !== 'paired'
    ? message(initial)
    : recent
      ? message(session.result)
      : tr('支持连续发送多个页面，可在 Sift 中统一全选审核（快捷键 Alt+Shift+S）。', 'Send multiple pages and review them together in Sift (shortcut: Alt+Shift+S).');
  await chrome.action.setBadgeText({ text: '' });
}
