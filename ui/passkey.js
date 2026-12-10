/* SPDX-License-Identifier: AGPL-3.0-or-later */
// Passkey sign-in and setup for pages rendered by comfylib's passkey package.
// Every control starts hidden and is revealed only where the browser
// supports passkeys, so without this script the option is simply absent.
(function (root) {
	const alphabet = /^[A-Za-z0-9_-]*$/;

	function supported(win) {
		const credentials = win && win.navigator && win.navigator.credentials;
		return !!(win && win.PublicKeyCredential && credentials &&
			typeof credentials.create === 'function' && typeof credentials.get === 'function');
	}

	function decode(text) {
		if (typeof text !== 'string' || !alphabet.test(text) || text.length % 4 === 1) throw new Error('bad encoding');
		const padded = text.replace(/-/g, '+').replace(/_/g, '/') + '==='.slice((text.length + 3) % 4);
		const binary = atob(padded);
		const out = new Uint8Array(binary.length);
		for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i);
		return out.buffer;
	}

	function encode(buffer) {
		const bytes = new Uint8Array(buffer);
		let binary = '';
		for (let i = 0; i < bytes.length; i++) binary += String.fromCharCode(bytes[i]);
		return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
	}

	function descriptors(list) {
		return (Array.isArray(list) ? list : []).map(item => ({ type: 'public-key', id: decode(item.id) }));
	}

	function creationOptions(o) {
		return Object.assign({}, o, {
			challenge: decode(o.challenge),
			user: Object.assign({}, o.user, { id: decode(o.user.id) }),
			excludeCredentials: descriptors(o.excludeCredentials),
		});
	}

	function requestOptions(o) {
		return Object.assign({}, o, { challenge: decode(o.challenge), allowCredentials: descriptors(o.allowCredentials) });
	}

	function registrationJSON(credential) {
		const id = encode(credential.rawId);
		return JSON.stringify({ id, rawId: id, type: credential.type, response: {
			clientDataJSON: encode(credential.response.clientDataJSON),
			attestationObject: encode(credential.response.attestationObject),
		} });
	}

	function assertionJSON(credential) {
		const id = encode(credential.rawId);
		const handle = credential.response.userHandle;
		return JSON.stringify({ id, rawId: id, type: credential.type, response: {
			clientDataJSON: encode(credential.response.clientDataJSON),
			authenticatorData: encode(credential.response.authenticatorData),
			signature: encode(credential.response.signature),
			userHandle: handle && handle.byteLength ? encode(handle) : '',
		} });
	}

	// Only a same-site path is followed, never another site.
	function safeRedirect(path, fallback) {
		if (typeof path === 'string' && /^\/(?![/\\])[^\s\\]*$/.test(path)) return path;
		return fallback;
	}

	function message(error) {
		if (error && error.name === 'NotAllowedError') return 'The passkey request was cancelled or timed out.';
		if (error && error.name === 'InvalidStateError') return 'This passkey is already saved.';
		return 'Something went wrong with the passkey. Try again.';
	}

	async function post(env, url, fields) {
		const response = await env.fetch(url, {
			method: 'POST', credentials: 'same-origin',
			headers: { 'Accept': 'application/json', 'Content-Type': 'application/x-www-form-urlencoded' },
			body: new URLSearchParams(fields).toString(),
		});
		let body = {};
		try { body = await response.json(); } catch (_) { body = {}; }
		return { ok: response.ok, body: body && typeof body === 'object' ? body : {} };
	}

	function status(control, text) {
		const box = control.closest('[data-passkey]');
		const line = box && box.querySelector('[data-passkey-status]');
		if (line) line.textContent = text;
	}

	async function signIn(button, env) {
		const mode = button.dataset.passkeySignIn === 'step' ? 'step' : 'sign-in';
		const csrf = button.dataset.csrf || '';
		button.disabled = true;
		status(button, '');
		try {
			const options = await post(env, '/login/passkey/options', { csrf, mode });
			if (!options.ok || !options.body.publicKey) return fail(button, env, options.body);
			const credential = await env.credentials.get({ publicKey: requestOptions(options.body.publicKey) });
			const result = await post(env, '/login/passkey/verify', { csrf, mode, credential: assertionJSON(credential) });
			if (!result.ok) return fail(button, env, result.body);
			env.location.assign(safeRedirect(result.body.redirect, '/'));
		} catch (error) {
			status(button, message(error));
		} finally {
			button.disabled = false;
		}
	}

	function fail(control, env, body) {
		status(control, typeof body.error === 'string' ? body.error : message(null));
		if (body.redirect) env.location.assign(safeRedirect(body.redirect, '/login'));
	}

	function showCodes(form, codes) {
		const section = form.ownerDocument.querySelector('[data-passkey-codes]');
		const list = section && section.querySelector('ul');
		if (!list) return false;
		codes.forEach(code => {
			const item = form.ownerDocument.createElement('li');
			const text = form.ownerDocument.createElement('code');
			text.textContent = String(code);
			item.appendChild(text);
			list.appendChild(item);
		});
		section.hidden = false;
		form.hidden = true;
		return true;
	}

	async function register(form, env) {
		const field = name => { const input = form.querySelector('[name="' + name + '"]'); return input ? input.value : ''; };
		const button = form.querySelector('button');
		if (button) button.disabled = true;
		status(form, '');
		try {
			const csrf = field('csrf');
			const options = await post(env, '/account/passkeys/options', { csrf, password: field('password') });
			if (!options.ok || !options.body.publicKey) return fail(form, env, options.body);
			const credential = await env.credentials.create({ publicKey: creationOptions(options.body.publicKey) });
			const result = await post(env, '/account/passkeys/register', { csrf, name: field('name'), credential: registrationJSON(credential) });
			if (!result.ok) return fail(form, env, result.body);
			if (Array.isArray(result.body.codes) && result.body.codes.length && showCodes(form, result.body.codes)) return;
			env.location.assign(safeRedirect(result.body.redirect, '/account/passkeys'));
		} catch (error) {
			status(form, message(error));
		} finally {
			if (button) button.disabled = false;
		}
	}

	function enhance(scope, win) {
		if (!supported(win)) return;
		scope.querySelectorAll('[data-passkey]').forEach(element => { element.hidden = false; });
	}

	if (typeof module !== 'undefined') {
		module.exports = { supported, decode, encode, creationOptions, requestOptions, registrationJSON, assertionJSON, safeRedirect, message, signIn, register, enhance };
	}
	if (root.document) {
		const env = () => ({ fetch: root.fetch.bind(root), credentials: root.navigator.credentials, location: root.location });
		root.document.addEventListener('DOMContentLoaded', () => enhance(root.document, root));
		root.document.addEventListener('click', event => {
			const button = event.target.closest && event.target.closest('[data-passkey-sign-in]');
			if (button && supported(root)) signIn(button, env());
		});
		root.document.addEventListener('submit', event => {
			const form = event.target.closest && event.target.closest('[data-passkey-register]');
			if (!form || !supported(root)) return;
			event.preventDefault();
			register(form, env());
		});
	}
})(typeof window !== 'undefined' ? window : globalThis);
