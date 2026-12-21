export const tr = (zh, en) => chrome.i18n.getUILanguage().startsWith('zh') ? zh : en;

export function message({ status, count, invalid }) {
  const labels = {
    version: tr('请检查本机 Sift 版本和接收端口。', 'Check the Sift version and receiver port.'),
    handled: tr('此批已确认或取消。', 'Already confirmed or discarded.'),
    empty: tr('没有找到链接。请先选中网址。', 'Select text containing links.'),
    unsupported: tr('页面受限或链接不受支持。请选择普通 HTTP(S) 网址。', 'Restricted page or unsupported link. Choose a regular HTTP(S) URL.'),
    limit: tr('每批最多 50 条，请分批发送。', 'Send up to 50 links at a time.'),
    unpaired: tr('请先与本机 Sift 配对。', 'Pair with Sift on this computer first.'),
    offline: tr('请启动 Sift 并开启扩展接收。', 'Open Sift and enable the browser receiver.'),
    revoked: tr('配对已撤销或替换，请重新配对。', 'Pairing revoked or replaced. Pair again.'),
    code: tr('请重新生成配对码。仍失败时请检查扩展来源和桌面端版本。', 'Try a new code. If pairing still fails, check the extension source and Sift version.'),
    timeout: tr('响应超时，请重试。', 'Request timed out. Try again.'),
    busy: tr('请求过多，请检查待处理批次或稍后重试。', 'Check pending batches or try again later.'),
    size: tr('内容过长，请分批发送。', 'Too much data. Split the batch.'),
    paired: tr('已配对', 'Paired'),
    delivered: tr(`已送达 ${count} 条，请回到 Sift 确认。`, `${count} delivered. Review in Sift.`),
  };
  return (labels[status] || tr('发送失败，请重试。', 'Delivery failed. Try again.')) +
    (invalid ? tr(`已忽略 ${invalid} 条无效链接。`, ` ${invalid} invalid link(s) ignored.`) : '');
}
