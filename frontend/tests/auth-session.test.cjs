const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ts = require('typescript');
const { randomUUID } = require('node:crypto');

const source = name => ts.transpileModule(fs.readFileSync(path.join(__dirname, '../src', name), 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, esModuleInterop: true },
    reportDiagnostics: true,
}).outputText;
const sessionCode = source('api/session.ts');
const deploymentCode = source('utils/deployment.ts');
const imageCode = source('utils/images.ts');
const utilCode = source('utils/auth.ts');
const clientCode = source('api/client.ts');
const rejection = status => Object.assign(new Error('request rejected'), { isAxiosError: true, response: status ? { status } : undefined });
const tokens = suffix => ({ token: `test-access-${suffix}`, accessExpiresAt: new Date(Date.now() + 900000).toISOString(), sessionExpiresAt: new Date(Date.now() + 604800000).toISOString() });

function environment() {
    const storage = new Map();
    const events = [];
    const queues = new Map();
    let refreshes = 0, concurrent = 0, maximum = 0;
    let failure = null;
    let logoutFailure = false;
    const scripted = new Map();
    const calls = [];
    const locks = { request: (name, run) => {
        const task = (queues.get(name) || Promise.resolve()).then(run);
        queues.set(name, task.catch(() => undefined));
        return task;
    } };
    const tab = (withLocks = true, pathname = "/") => {
        const ownEvents = [];
        events.push(ownEvents);
        const localStorage = {
            getItem: key => storage.get(key) ?? null,
            setItem: (key, value) => {
                storage.set(key, value);
                for (const other of events) if (other !== ownEvents) other.forEach(cb => cb({ key }));
            },
            removeItem: key => storage.delete(key),
        };
        const http = { post: async (url, body, config) => {
            calls.push({ url, body, config });
            if (scripted.has(url)) {
                const next = scripted.get(url).shift();
                if (next instanceof Error) throw next;
                if (!next) throw new Error("unexpected scripted request");
                return next;
            }
            if (url === '/auth/refresh') {
                refreshes++;
                concurrent++; maximum = Math.max(maximum, concurrent);
                await new Promise(resolve => setImmediate(resolve));
                concurrent--;
                if (failure) throw failure;
                return { data: tokens(refreshes) };
            }
            if (url === '/auth/logout') {
                if (logoutFailure) throw rejection(503);
                return { status: 204 };
            }
            return { data: { ...tokens('login'), requiresTwoFactor: false } };
        } };
        let interceptRequest, interceptResponse, interceptSuccess;
        const api = { interceptors: { request: { use: fn => { interceptRequest = fn; } }, response: { use: (ok, fn) => { interceptSuccess = ok; interceptResponse = fn; } } }, request: async config => interceptRequest(config) };
        const bases = [];
        const axios = { create: config => { bases.push(config.baseURL); return http; }, isAxiosError: err => Boolean(err?.isAxiosError) };
        const context = { localStorage, window: { location: { pathname }, isSecureContext: true, addEventListener: (_name, fn) => ownEvents.push(fn) }, navigator: { locks: withLocks ? locks : undefined }, crypto: { randomUUID }, TextEncoder, URL, console, Date, Error, Set, Promise };
        function load(code, modules = {}) {
            const exports = {};
            vm.runInNewContext(code, { ...context, exports, require: name => modules[name] ?? axios });
            return exports;
        }
        const deployment = load(deploymentCode);
        const session = load(sessionCode, { '../utils/deployment': deployment });
        load(clientCode, { './session': session, '../utils/deployment': deployment, axios: { ...axios, create: config => { bases.push(config.baseURL); return api; } } });
        return { session, bases, deployment, images: load(imageCode, { './deployment': deployment }), utils: load(utilCode), request: config => interceptRequest(config), responseError: error => interceptResponse(error), responseSuccess: response => interceptSuccess(response) };
    };
    return { tab, storage, calls, script: (url, responses) => scripted.set(url, [...responses]), counts: () => ({ refreshes, maximum }), fail: err => { failure = err; }, failLogout: () => { logoutFailure = true; } };
}

test('password policy uses Unicode code points and UTF-8 bytes; OTP preserves leading zero', () => {
    const { utils } = environment().tab();
    assert.equal(utils.validatePassword('a'.repeat(14)) !== null, true);
    assert.equal(utils.validatePassword('a'.repeat(15)), null);
    assert.equal(utils.validatePassword('😀'.repeat(18)), null);
    assert.equal(utils.validatePassword('😀'.repeat(19)) !== null, true);
    assert.equal(utils.validOTP('012345'), true);
    assert.equal(utils.validOTP('１２３４５６'), false);
});

test('same-tab refresh is single-flight; cross-tab refresh uses one lock', async () => {
    const env = environment();
    const a = env.tab().session, b = env.tab().session;
    const first = a.refreshSession();
    assert.equal(a.refreshSession(), first);
    await Promise.all([first, b.refreshSession()]);
    assert.deepEqual(env.counts(), { refreshes: 2, maximum: 1 });
    assert.equal(a.sessionSnapshot().status, 'active');
    assert.equal(b.sessionSnapshot().status, 'active');
    assert.equal(env.calls[0].config.headers['X-GeoGuide-CSRF'], '1');
});

test('confirmed 401 clears access, no persistent token', async () => {
    const env = environment();
    env.storage.set('token', 'legacy');
    const a = env.tab().session;
    await a.refreshSession();
    env.fail(rejection(401));
    assert.equal(await a.refreshSession(), null);
    assert.equal(a.sessionSnapshot().status, 'anonymous');
    assert.equal(a.sessionSnapshot().token, null);
    assert.equal(env.storage.has('token'), false);
    assert.ok([...env.storage.values()].every(value => !value.includes('test-access')));
});

test('ambiguous refresh failure blocks automatic replay in other tabs and after reload', async () => {
    const env = environment();
    const a = env.tab().session;
    env.fail(rejection());
    await assert.rejects(a.refreshSession());
    assert.equal(a.sessionSnapshot().status, 'unavailable');
    const b = env.tab().session;
    assert.equal(await b.refreshSession(), null);
    assert.equal(env.counts().refreshes, 1);
    await b.loginSession({ identifier: 'test', password: 'example' });
    assert.equal(b.sessionSnapshot().status, 'active');
});

test('login in another tab invalidates local identity; failed logout does not report success', async () => {
    const env = environment();
    const a = env.tab().session, b = env.tab().session;
    await a.refreshSession();
    await b.loginSession({ identifier: 'test', password: 'example' });
    assert.equal(a.sessionSnapshot().token, null);
    env.failLogout();
    await assert.rejects(b.endSession());
    assert.equal(b.sessionSnapshot().status, 'active');
});

test('no unlocked refresh fallback', async () => {
    const env = environment();
    const a = env.tab(false).session;
    await assert.rejects(a.refreshSession(), /Web Locks/);
    assert.equal(env.counts().refreshes, 0);
});

test('old request cannot replay under a different login; writes are not replayed', async () => {
    const env = environment();
    const a = env.tab();
    await a.session.refreshSession();
    const config = await a.request({ url: '/auth/profile', method: 'get', headers: {} });
    await a.session.loginSession({ identifier: 'another', password: 'example' });
    await assert.rejects(a.responseError({ response: { status: 401 }, config }));
    assert.throws(() => a.responseSuccess({ config, data: {} }), /Session changed/);
    const write = await a.request({ url: '/trips', method: 'post', headers: {} });
    await assert.rejects(a.responseError({ response: { status: 401 }, config: write }));
    assert.equal(env.counts().refreshes, 1);
});


test('due password continuation stays in memory and never creates a session', async () => {
    const env = environment();
    const a = env.tab().session;
    const proof = 'p'.repeat(43);
    env.script('/auth/login', [{data: {requiresTwoFactor: false, requiresPasswordChange: true, passwordChangeProof: proof, expiresAt: new Date(Date.now()+300000).toISOString()}}]);
    env.script('/auth/password/change', [{status:204}]);
    await a.loginSession({identifier:'test-user', password:'test-only-password'});
    assert.equal(a.sessionSnapshot().token, null);
    assert.equal(a.pendingPasswordChange().passwordChangeProof, proof);
    assert.equal(await a.refreshSession(), null);
    assert.equal(env.counts().refreshes, 0);
    assert.ok([...env.storage.values()].every(value => !value.includes(proof)));
    await a.finishPasswordChange(proof,'test-new-password');
    assert.equal(a.pendingPasswordChange(), null);
    assert.equal(a.sessionSnapshot().token, null);
    const complete = env.calls.find(call => call.url === '/auth/password/change');
    assert.equal(complete.config, undefined);
    assert.equal(complete.body.passwordChangeProof, proof);
    await assert.rejects(a.finishPasswordChange(proof,'test-new-password'));
    assert.equal(env.calls.filter(call => call.url === '/auth/password/change').length,1);
});

test('voluntary password change is bound to the identity revision and bearer', async () => {
    const env = environment();
    const a = env.tab().session;
    await a.loginSession({identifier:'test',password:'test-password'});
    const revision = a.sessionSnapshot().revision;
    const proof = 'q'.repeat(43);
    env.script('/auth/password/change/start', [{data:{requiresTwoFactor:true,challengeId:'change-challenge'}}]);
    env.script('/auth/password/change/verify', [{data:{requiresTwoFactor:false,passwordChangeProof:proof,expiresAt:new Date(Date.now()+300000).toISOString()}}]);
    const start = await a.startPasswordChange('test-password',revision);
    const result = await a.verifyPasswordChangeFactor(start.challengeId,'012345',revision);
    assert.equal(result.passwordChangeProof,proof);
    await a.loginSession({identifier:'other-test',password:'test-password'});
    await assert.rejects(a.finishPasswordChange(proof,'test-new-password',revision));
    assert.equal(env.calls.filter(call=>call.url==='/auth/password/change').length,0);
    assert.ok(env.calls.filter(call=>call.url.startsWith('/auth/password/change/')).every(call=>call.config.headers.Authorization==='Bearer test-access-login'));
});

test('a lost completion response clears local proof and blocks automatic replay', async () => {
    const env = environment();
    const a = env.tab().session;
    const proof = 'r'.repeat(43);
    env.script('/auth/2fa/verify', [{data:{requiresPasswordChange:true,passwordChangeProof:proof,expiresAt:new Date(Date.now()+300000).toISOString()}}]);
    await a.completeSecondFactor({challengeId:'challenge',code:'012345'});
    env.script('/auth/password/change',[rejection()]);
    await assert.rejects(a.finishPasswordChange(proof,'test-new-password'));
    assert.equal(a.pendingPasswordChange(),null);
    assert.equal(a.sessionSnapshot().status,'unavailable');
    await assert.rejects(a.finishPasswordChange(proof,'test-new-password'));
    assert.equal(env.calls.filter(call=>call.url==='/auth/password/change').length,1);
});


test('mirror has separate API prefix, media paths and session marker', async () => {
    const env = environment();
    const main = env.tab(true, '/countries'), mirror = env.tab(true, '/mirror/profile');
    assert.deepEqual(main.bases, ['/api/v1', '/api/v1']);
    assert.deepEqual(mirror.bases, ['/mirror/api/v1', '/mirror/api/v1']);
    assert.equal(mirror.images.getImageUrl('http://seaweedfs:8333/static/a?sig=example'), '/mirror/media/static/a?sig=example');
    assert.equal(main.images.getImageUrl('/media/static/a'), '/media/static/a');
    assert.equal(mirror.deployment.deploymentPath('/default-avatar.png'), '/mirror/default-avatar.png');
    await main.session.refreshSession();
    await mirror.session.refreshSession();
    await main.session.endSession();
    assert.equal(mirror.session.sessionSnapshot().status, 'active');
});
