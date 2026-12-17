'use strict';

(() => {
  // The companion issues a token to one browser tab. Discard the fragment before
  // rendering the page, including malformed and expired login links.
  const key = 'meadowvm.connect.session';
  const validToken = /^[0-9a-f]{64}$/i;
  function loadToken() {
    const supplied = new URLSearchParams(location.hash.slice(1)).get('token');
    if (location.hash) history.replaceState(null, '', location.pathname + location.search);
    let value = supplied || '';
    try {
      if (supplied === null) value = sessionStorage.getItem(key) || '';
      if (validToken.test(value)) sessionStorage.setItem(key, value);
      else sessionStorage.removeItem(key);
    } catch { /* Keep this visit usable without persistent storage. */ }
    return validToken.test(value) ? value : '';
  }
  let token = loadToken();
  const expired = '请重新打开 Windows 上的 MeadowVM Connect 伴侣，从它打开的网页连接。';

  async function post(path, data, signal, keepalive = false) {
    const response = await fetch(path, {
      method: 'POST',
      headers: { Authorization: 'Bearer ' + token, 'Content-Type': 'application/json' },
      body: JSON.stringify(data),
      redirect: 'error',
      credentials: 'omit',
      cache: 'no-store',
      signal,
      keepalive,
    });
    if (response.status === 401 || response.status === 403) {
      token = '';
      try {
        sessionStorage.removeItem(key);
      } catch { /* Storage unavailable. */ }
      throw new Error(expired);
    }
    const body = await response.json().catch(() => ({}));
    if (!response.ok || body.error) {
      const text = typeof body.error === 'string' ? body.error.slice(0, 350) : '本机伴侣无法完成请求。';
      const rejection = new Error(text.replace(/[0-9a-f]{64}/gi, '[已隐藏]'));
      rejection.refused = true;
      throw rejection;
    }
    return body;
  }

  function validHost(host) {
    if (!host || host.length > 253) return false;
    if (host.includes(':')) {
      if (!/^[a-f0-9:.]+$/i.test(host)) return false;
      try {
        return !!new URL('http://[' + host + ']/').hostname;
      } catch {
        return false;
      }
    }
    if (/^[0-9.]+$/.test(host)) {
      const octets = host.split('.');
      return octets.length === 4 && octets.every((s) => /^(0|[1-9]\d{0,2})$/.test(s) && Number(s) <= 255);
    }
    return host.split('.').every((s) => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i.test(s));
  }

  document.addEventListener('DOMContentLoaded', () => {
    const byId = (id) => document.getElementById(id);
    const setup = byId('setup'), desktop = byId('desktop'), screen = byId('screen');
    const start = byId('start'), cancel = byId('cancel'), notice = byId('notice');
    const host = byId('host'), user = byId('user'), status = byId('status'), opening = byId('opening');
    const passwordDialog = byId('password-dialog'), password = byId('password'), help = byId('help-dialog');
    let current = null, stopping = false;
    function message(text, error = false) {
      notice.textContent = text;
      notice.hidden = !text;
      notice.classList.toggle('error', error);
    }
    function idle(text = '', error = false) {
      setup.hidden = false;
      desktop.hidden = true;
      start.hidden = false;
      cancel.hidden = true;
      host.disabled = user.disabled = start.disabled = !token;
      message(token ? text : expired, error || !token);
    }
    function askPassword(session) {
      if (current !== session) return Promise.resolve(null);
      byId('password-target').textContent = '连接 ' + session.host + ' 的屏幕共享';
      password.value = '';
      return new Promise((resolve) => {
        session.answer = (value) => {
          session.answer = null;
          password.value = '';
          passwordDialog.close();
          resolve(value);
        };
        passwordDialog.showModal();
        password.focus();
      });
    }
    async function stop(text = '已断开连接。', error = false, retry = false) {
      const session = current;
      if (!session || stopping) return;
      stopping = true;
      current = null; // Invalidate callbacks before the viewer emits its final status.
      clearTimeout(session.limit);
      clearInterval(session.clock);
      session.controller.abort();
      session.answer?.(null);
      session.ticket = null;
      try {
        session.viewer?.disconnect();
      } catch { /* Still close the SSH tunnel below. */ }
      session.viewer = null;
      screen.replaceChildren();
      if (document.fullscreenElement === desktop) document.exitFullscreen().catch(() => {});
      desktop.hidden = true;
      setup.hidden = false;
      start.hidden = true;
      cancel.hidden = true;
      message('正在关闭连接…');
      const controller = new AbortController();
      const limit = setTimeout(() => controller.abort(), 8000);
      try {
        if (token) await post('/disconnect', {}, controller.signal);
      } catch {
        retry = false;
        text = '未能确认 SSH 通道已经关闭。请检查 Windows 伴侣终端，或退出伴侣后重新打开。';
        error = true;
      } finally {
        clearTimeout(limit);
        stopping = false;
      }
      if (retry && token) connect();
      else idle(text, error);
    }
    function showDesktop(session) {
      if (current !== session) return;
      if (help.open) help.close();
      setup.hidden = true;
      desktop.hidden = false;
      byId('target').textContent = session.user + '@' + session.host;
      byId('target').title = byId('target').textContent;
      opening.hidden = false;
      opening.textContent = '正在连接 Mac 屏幕…';
      status.classList.remove('online');
      status.textContent = '连接中';
      function onStatus(text, online = false) {
        if (current !== session) return;
        if (online) {
          opening.hidden = true;
          status.textContent = '已连接';
          status.classList.add('online');
        } else if (/^(正在|等待)/.test(text)) {
          opening.hidden = false;
          opening.textContent = text;
          status.textContent = '连接中';
          status.classList.remove('online');
        } else {
          queueMicrotask(() => {
            if (current === session) stop(text || '屏幕共享连接已经结束。', text !== '已断开');
          });
        }
      }
      session.viewer = globalThis.attachDesktop(screen, {
        request: () => {
          if (current !== session || !session.ticket) return Promise.reject(new Error('桌面票据已失效'));
          const ticket = session.ticket;
          session.ticket = null;
          return Promise.resolve({ ticket });
        },
        askPassword: () => askPassword(session),
        onStatus,
      });
    }
    async function connect() {
      if (current || stopping) return;
      if (!token) {
        idle();
        return;
      }
      const address = host.value.trim();
      const name = user.value.trim();
      if (!validHost(address)) {
        message('请输入主机名或 IP 地址，不要加协议、路径或端口。', true);
        host.focus();
        return;
      }
      if (!/^[a-z_][a-z0-9._-]{0,63}$/i.test(name)) {
        message('请使用 Mac 用户短名，不要填写显示名称或邮箱。', true);
        user.focus();
        return;
      }
      if (typeof globalThis.attachDesktop !== 'function') {
        message('桌面组件没有加载成功，请刷新页面。', true);
        return;
      }
      host.value = address;
      user.value = name;
      const session = {
        host: address,
        user: name,
        controller: new AbortController(),
        ticket: null,
        viewer: null,
        answer: null,
      };
      current = session;
      host.disabled = true;
      user.disabled = true;
      start.hidden = true;
      cancel.hidden = false;
      const started = Date.now();
      function waiting() {
        if (current === session) {
          message(
            '请查看 Windows 伴侣终端，按提示核对主机密钥并完成 SSH 认证。\n正在连接 · ' +
              Math.floor((Date.now() - started) / 1000) + ' 秒',
          );
        }
      }
      waiting();
      session.clock = setInterval(waiting, 1000);
      session.limit = setTimeout(() => session.controller.abort(), 95000);
      try {
        const response = await post('/connect', { host: address, user: name }, session.controller.signal);
        if (current !== session) return;
        clearTimeout(session.limit);
        clearInterval(session.clock);
        if (typeof response.ticket !== 'string' || !response.ticket) {
          throw new Error('未获取到桌面连接票据，请重试。');
        }
        session.ticket = response.ticket;
        showDesktop(session);
      } catch (e) {
        if (current !== session) return;
        const text = e.name === 'AbortError'
          ? '连接超时，请在伴侣终端完成认证后重试。'
          : e instanceof TypeError
          ? '无法连接本机伴侣，请确认伴侣终端仍在运行。'
          : e.message;
        // An HTTP rejection (notably 409) can mean a different tab already owns
        // the connection. Never issue /disconnect against that user's session.
        if (e.refused || !token) {
          clearTimeout(session.limit);
          clearInterval(session.clock);
          current = null;
          idle(text, true);
          return;
        }
        await stop(text, true);
      }
    }
    byId('connect').addEventListener('submit', (event) => {
      event.preventDefault();
      connect();
    });
    byId('password-form').addEventListener('submit', (event) => {
      event.preventDefault();
      current?.answer?.(password.value);
    });
    function deny() {
      stop('已取消连接。');
    }
    passwordDialog.addEventListener('cancel', (event) => {
      event.preventDefault();
      deny();
    });
    byId('deny').addEventListener('click', deny);
    byId('cancel').addEventListener('click', deny);
    byId('disconnect').addEventListener('click', () => stop());
    byId('reconnect').addEventListener('click', () => stop('', false, true));
    byId('show-help').addEventListener('click', () => help.showModal());
    byId('dismiss-help').addEventListener('click', () => help.close());
    byId('fullscreen').addEventListener('click', async () => {
      try {
        if (document.fullscreenElement === desktop) await document.exitFullscreen();
        else await desktop.requestFullscreen();
      } catch {
        status.textContent = '无法进入全屏';
      }
    });
    document.addEventListener('fullscreenchange', () => {
      const full = document.fullscreenElement === desktop;
      byId('fullscreen').querySelector('span').textContent = full ? '退出全屏' : '全屏';
      if (full) screen.querySelector('canvas')?.focus({ preventScroll: true });
    });
    globalThis.addEventListener('pagehide', () => {
      const session = current;
      if (!session) return;
      current = null;
      clearTimeout(session.limit);
      clearInterval(session.clock);
      session.controller.abort();
      session.answer?.(null);
      session.ticket = null;
      try {
        session.viewer?.disconnect();
      } catch { /* Best-effort cleanup while leaving this tab. */ }
      screen.replaceChildren();
      if (token) post('/disconnect', {}, undefined, true).catch(() => {});
    });
    globalThis.addEventListener('pageshow', (e) => {
      if (e.persisted) idle('已离开之前的会话，请重新连接。');
    });
    idle();
  }, { once: true });
})();
