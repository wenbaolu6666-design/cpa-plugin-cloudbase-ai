const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');

const html = fs.readFileSync(path.join(__dirname, '..', 'internal', 'cloudbase', 'panel.html'), 'utf8');

const scripts = [...html.matchAll(/<script>([\s\S]*?)<\/script>/g)].map((match) => match[1]);
assert.equal(scripts.length, 1, 'expected exactly one inline script');
assert.ok(scripts[0].trim().length > 100, 'inline script is unexpectedly short');
new Function(scripts[0]);

assert.ok(html.includes('云开发 AI 资源包'));
assert.ok(html.includes('来源治理提醒'));
assert.ok(html.includes('2026-12-24'));
assert.ok(html.includes('账号授权'), 'missing OAuth account authorization guidance');
assert.ok(html.includes('oauth_required'), 'missing OAuth required badge state');
assert.ok(html.includes('/v0/management/cloudbase-ai/api/state'));
assert.ok(html.includes('/v0/management/cloudbase-ai/api/official-usage'));
assert.ok(html.includes('Authorization'));
assert.ok(html.includes('X-Management-Key'));
assert.ok(html.includes('rejectedKey'), 'missing management key rejection guard');
assert.ok(html.includes('isPrintableASCIIKey'), 'missing non-ASCII management key guard');
assert.ok(html.includes('officialUsage7Btn') && html.includes('officialUsage30Btn'), 'missing official usage query controls');
assert.ok(!html.includes("localStorage.setItem('cloudbase-ai-admin-key'"), 'management key must not be persisted in shared localStorage');
assert.ok(!html.includes('<script src='), 'remote scripts are not allowed');
assert.ok(!html.includes('YOUR_API_KEY'), 'placeholder secret leaked into HTML');
assert.ok(!html.includes('secret-api-key'), 'test secret leaked into HTML');

console.log('panel.test.cjs: ok');
