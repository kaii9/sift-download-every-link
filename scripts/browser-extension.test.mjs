import test from 'node:test';
import assert from 'node:assert/strict';
import { extract } from '../browser-extension/links.mjs';

test('selection sends only ordered unique HTTP(S) URLs, retaining query and fragment', () => {
  const link = 'https://example.org/watch?id=2&s=a%2Bb#t=10';
  assert.deepEqual(extract(`备注 （${link}） ${link}，http://example.org/a.pdf。 ftp://invalid.test/a`, true),
    { urls: [link, 'http://example.org/a.pdf'], invalid: 1 });
});

test('reject unsupported pages, embedded credentials and empty text', () => {
  for (const value of ['file:///a', 'chrome://extensions/', 'edge://settings', 'javascript:void(0)', 'https://user:pass@example.org', undefined]) {
    assert.throws(() => extract(value), /unsupported/);
  }
  assert.throws(() => extract('plain text', true), /empty/);
});

test('enforce the limit after deduplication without truncation', () => {
  const urls = Array.from({ length: 50 }, (_, i) => 'https://example.org/' + i);
  assert.deepEqual(extract([...urls, urls[0]].join('\n'), true).urls, urls);
  assert.throws(() => extract([...urls, 'https://example.org/50'].join('\n'), true), /limit/);
});

test('separate notes and consecutive URLs, keep balanced brackets and escaped queries', () => {
  const a = 'https://example.org/a(b)', b = 'https://例子.测试/中文?q=%26%3D+a#1';
  assert.deepEqual(extract('备注 (' + a + '). ' + a + ',' + b + '：说明', true).urls, [a, new URL(b).href]);
  assert.deepEqual(extract('[https://[::1]/v[2]]', true).urls, ['https://[::1]/v[2]']);
  assert.equal(extract('https://example.org/file?q=x!').urls[0], 'https://example.org/file?q=x!');
});
test('reject malformed input rather than repairing it to another address', () => {
  for (const value of ['http:bad', 'https:///domain', 'https://a/b note', 'https://a\\b', 'edge://settings/', 'https://a:88888/']) {
    assert.throws(() => extract(value), /unsupported/);
  }
  assert.throws(() => extract('', true), /empty/);
  assert.throws(() => extract('javascript:https://example.org/', true), /unsupported/);
});
