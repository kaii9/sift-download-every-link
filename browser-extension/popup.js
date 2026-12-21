import { message, tr } from './messages.js';

const $ = selector => document.querySelector(selector);
document.documentElement.lang = chrome.i18n.getUILanguage();
$('#send').textContent = tr('发送当前页面', 'Send current page');
$('#settings').textContent = tr('与桌面端配对', 'Pair with desktop');
$('#pair').textContent = tr('配对', 'Pair');
$('input').placeholder = tr('8 位配对码', '8-digit code');
$('#hint').textContent = tr('打开 Sift → 偏好设置 → 网络与手机访问 → 浏览器扩展，开启接收并生成配对码。', 'In Sift → Settings → Network & Remote → Browser extension, enable receiving and create a code.');
$('input').setAttribute('aria-label', $('input').placeholder);
let submitted = false;
function connected(status) {
  const paired = ['paired', 'delivered', 'handled'].includes(status);
  $('#state').textContent = paired ? message({ status: 'paired' }) : tr('未连接', 'Disconnected');
  $('details').open = ['revoked', 'unpaired', 'code'].includes(status);
  $('#send').disabled = !paired && $('details').open;
}
async function submit(action, value) {
  submitted = true;
  $('#' + action).disabled = true;
  $('#result').textContent = tr('正在连接…', 'Connecting…');
  try {
    const response = await chrome.runtime.sendMessage({ action, value });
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
  await submit('send', tab?.url);
};
$('form').onsubmit = e => {
  e.preventDefault();
  void submit('pair', $('input').value);
};

const initial = await chrome.runtime.sendMessage({ action: 'status' });
const { result, resultAt } = await chrome.storage.session.get(['result', 'resultAt']);
if (!submitted) {
  connected(initial.status);
  const recent = result && result.status !== 'paired' && Date.now() - resultAt < 120000;
  $('#result').textContent = initial.status !== 'paired' ? message(initial) : recent ? message(result) : tr('发送后请在 Sift 中确认。', 'Review and confirm in Sift.');
  await chrome.action.setBadgeText({ text: '' });
}
