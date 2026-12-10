// SPDX-License-Identifier: AGPL-3.0-or-later
const assert = require('node:assert/strict');
const test = require('node:test');
const passkey = require('../ui/passkey.js');

const bytes = values => new Uint8Array(values).buffer;

test('passkey support is detected only with the full browser API', () => {
	const credentials = { create() {}, get() {} };
	assert.equal(passkey.supported({ PublicKeyCredential: function () {}, navigator: { credentials } }), true);
	assert.equal(passkey.supported({ navigator: { credentials } }), false);
	assert.equal(passkey.supported({ PublicKeyCredential: function () {}, navigator: {} }), false);
	assert.equal(passkey.supported({ PublicKeyCredential: function () {}, navigator: { credentials: { get() {} } } }), false);
	assert.equal(passkey.supported(undefined), false);
});

test('base64url round trips every length and refuses other alphabets', () => {
	for (let n = 0; n < 70; n++) {
		const input = Array.from({ length: n }, (_, i) => (i * 37 + n) & 255);
		const text = passkey.encode(bytes(input));
		assert.match(text, /^[A-Za-z0-9_-]*$/);
		assert.deepEqual(Array.from(new Uint8Array(passkey.decode(text))), input);
	}
	for (const bad of ['a+b', 'a/b', 'AA==', 'A', 12, null]) {
		assert.throws(() => passkey.decode(bad), /bad encoding/);
	}
});

test('options from the server become the buffers the browser expects', () => {
	const created = passkey.creationOptions({ challenge: 'AQID', user: { id: 'BAU', name: 'ana' }, excludeCredentials: [{ type: 'public-key', id: 'Bg' }], attestation: 'none' });
	assert.deepEqual(Array.from(new Uint8Array(created.challenge)), [1, 2, 3]);
	assert.deepEqual(Array.from(new Uint8Array(created.user.id)), [4, 5]);
	assert.equal(created.user.name, 'ana');
	assert.equal(created.attestation, 'none');
	assert.deepEqual(Array.from(new Uint8Array(created.excludeCredentials[0].id)), [6]);
	const requested = passkey.requestOptions({ challenge: 'AQID', rpId: 'example.org' });
	assert.deepEqual(requested.allowCredentials, []);
	assert.equal(requested.rpId, 'example.org');
});

test('credentials are posted back as the JSON the server reads', () => {
	const registration = JSON.parse(passkey.registrationJSON({ rawId: bytes([1]), type: 'public-key', response: { clientDataJSON: bytes([2]), attestationObject: bytes([3]) } }));
	assert.deepEqual(registration, { id: 'AQ', rawId: 'AQ', type: 'public-key', response: { clientDataJSON: 'Ag', attestationObject: 'Aw' } });
	const assertion = JSON.parse(passkey.assertionJSON({ rawId: bytes([1]), type: 'public-key', response: { clientDataJSON: bytes([2]), authenticatorData: bytes([3]), signature: bytes([4]), userHandle: null } }));
	assert.equal(assertion.response.userHandle, '');
	assert.equal(assertion.response.signature, 'BA');
});

test('only same-site paths are followed', () => {
	for (const good of ['/', '/home', '/account/passkeys']) assert.equal(passkey.safeRedirect(good, '/x'), good);
	for (const bad of ['//evil.example', '/\\evil.example', 'https://evil.example', 'javascript:alert(1)', '/a b', '', null, 5]) {
		assert.equal(passkey.safeRedirect(bad, '/x'), '/x');
	}
});

test('errors are described in plain words', () => {
	assert.match(passkey.message({ name: 'NotAllowedError' }), /cancelled/);
	assert.match(passkey.message({ name: 'InvalidStateError' }), /already saved/);
	assert.match(passkey.message(new Error('x')), /Try again/);
});

function control(dataset) {
	const status = { textContent: '' };
	const box = { querySelector: () => status };
	return { dataset, disabled: false, status, closest: () => box };
}

function response(ok, body) {
	return { ok, json: async () => body };
}

test('sign-in posts the challenge answer and follows only a local redirect', async () => {
	const button = control({ passkeySignIn: 'sign-in', csrf: 'tok' });
	const posted = [];
	const env = {
		fetch: async (url, init) => {
			posted.push([url, new URLSearchParams(init.body)]);
			return url.endsWith('/options') ? response(true, { publicKey: { challenge: 'AQID', rpId: 'example.org' } }) : response(true, { redirect: '//evil.example' });
		},
		credentials: { get: async ({ publicKey }) => {
			assert.equal(publicKey.challenge.byteLength, 3);
			return { rawId: bytes([1]), type: 'public-key', response: { clientDataJSON: bytes([2]), authenticatorData: bytes([3]), signature: bytes([4]), userHandle: bytes([5]) } };
		} },
		location: { assign(path) { this.path = path; } },
	};
	await passkey.signIn(button, env);
	assert.equal(posted[0][0], '/login/passkey/options');
	assert.equal(posted[0][1].get('csrf'), 'tok');
	assert.equal(posted[0][1].get('mode'), 'sign-in');
	assert.equal(JSON.parse(posted[1][1].get('credential')).response.userHandle, 'BQ');
	assert.equal(env.location.path, '/');
	assert.equal(button.disabled, false);
});

test('a refused or cancelled sign-in shows a message and stays put', async () => {
	const button = control({ passkeySignIn: 'step', csrf: 'tok' });
	const env = {
		fetch: async () => response(true, { publicKey: { challenge: 'AQID' } }),
		credentials: { get: async () => { const e = new Error('no'); e.name = 'NotAllowedError'; throw e; } },
		location: { assign() { throw new Error('must not navigate'); } },
	};
	await passkey.signIn(button, env);
	assert.match(button.status.textContent, /cancelled/);
	const refused = control({ passkeySignIn: 'sign-in', csrf: 'tok' });
	await passkey.signIn(refused, { fetch: async () => response(false, { error: 'That passkey did not work.' }), location: env.location });
	assert.equal(refused.status.textContent, 'That passkey did not work.');
});

test('a first passkey shows its recovery codes as text, never as markup', async () => {
	const items = [];
	const list = { appendChild: item => items.push(item) };
	const section = { hidden: true, querySelector: () => list };
	const doc = { querySelector: () => section, createElement: tag => ({ tag, children: [], textContent: '', appendChild(c) { this.children.push(c); } }) };
	const status = { textContent: '' };
	const inputs = { csrf: 'tok', password: 'pw', name: 'Laptop' };
	const form = {
		hidden: false, ownerDocument: doc, dataset: {},
		closest: () => ({ querySelector: () => status }),
		querySelector: selector => {
			const match = /name="(\w+)"/.exec(selector);
			return match ? { value: inputs[match[1]] } : { disabled: false };
		},
	};
	const env = {
		fetch: async url => url.endsWith('/options')
			? response(true, { publicKey: { challenge: 'AQID', user: { id: 'AQ' } } })
			: response(true, { codes: ['<b>ABCDE-FGHJK</b>'], redirect: '/account/passkeys' }),
		credentials: { create: async () => ({ rawId: bytes([1]), type: 'public-key', response: { clientDataJSON: bytes([2]), attestationObject: bytes([3]) } }) },
		location: { assign() { throw new Error('must stay to show codes'); } },
	};
	await passkey.register(form, env);
	assert.equal(section.hidden, false);
	assert.equal(form.hidden, true);
	assert.equal(items[0].children[0].textContent, '<b>ABCDE-FGHJK</b>');
});

test('enhancement reveals controls only where passkeys work', () => {
	const elements = [{ hidden: true }, { hidden: true }];
	const scope = { querySelectorAll: () => elements };
	passkey.enhance(scope, {});
	assert.equal(elements[0].hidden, true);
	passkey.enhance(scope, { PublicKeyCredential: function () {}, navigator: { credentials: { create() {}, get() {} } } });
	assert.equal(elements.every(e => !e.hidden), true);
});
