// MeadowVM adapter, MIT. noVNC sources and build instructions sit alongside it.
import RFB from './novnc/core/rfb.js';
import { initLogging } from './novnc/core/util/logging.js';

// Never log the one-use ticket path or server-controlled diagnostic details.
initLogging('none');

const mounted = new WeakMap();

window.attachDesktop = function attachDesktop(parent, options) {
  if (!(parent instanceof HTMLElement) || typeof options?.request !== 'function') {
    throw new TypeError('需要桌面容器和会话申请函数');
  }
  mounted.get(parent)?.disconnect();
  let current;
  const report = (text, connected = false) => options.onStatus?.(text, connected);

  function forget(session) {
    clearTimeout(session.timer);
    if (session.credentials) {
      delete session.credentials.password;
      session.credentials = null;
    }
  }

  function close(text) {
    const session = current;
    current = undefined;
    if (session) {
      forget(session);
      session.client?.disconnect();
      session.host.remove();
    }
    if (mounted.get(parent) === controller) mounted.delete(parent);
    if (text) report(text);
  }

  async function reconnect() {
    const owner = mounted.get(parent);
    if (owner && owner !== controller) return;
    close();
    mounted.set(parent, controller);
    const session = { host: document.createElement('div'), online: false };
    current = session;
    const active = () => current === session;
    const timeout = (ms) => {
      clearTimeout(session.timer);
      session.timer = setTimeout(() => {
        if (active()) close('连接超时，请重连。');
      }, ms);
    };
    report('正在申请桌面会话…');
    timeout(20000);
    try {
      const { ticket } = await options.request();
      if (!active()) return;
      if (typeof ticket !== 'string' || !ticket || ticket === '.' || ticket === '..') {
        throw new Error('Invalid ticket');
      }
      const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
      const url = proto + '//' + location.host + '/api/desktop/' + encodeURIComponent(ticket);
      const host = session.host;
      host.style.cssText = 'width:100%;height:100%;min-width:0;min-height:0;overflow:hidden;contain:size layout paint;';
      parent.replaceChildren(host);
      report('正在连接图形桌面…');
      const client = session.client = new RFB(host, url, {
        shared: true, wsProtocols: ['binary'],
      });
      client.focusOnClick = true;
      client.scaleViewport = true;
      client.resizeSession = false;
      client.showDotCursor = true;
      client.background = '#10141b';
      client.qualityLevel = 7;
      client.compressionLevel = 2;
      const canvas = host.querySelector('canvas');
      if (canvas) {
        canvas.setAttribute('aria-label', '远程桌面，点击后输入');
        canvas.tabIndex = 0;
        canvas.style.touchAction = 'none';
      }
      client.addEventListener('connect', () => {
        if (!active()) return;
        forget(session);
        session.online = true;
        report('已连接', true);
        if (active() && host.isConnected) client.focus({ preventScroll: true });
      });
      client.addEventListener('disconnect', event => {
        if (!active()) return;
        current = undefined;
        forget(session);
        session.host.remove();
        report(session.reason || (event.detail.clean ? '已断开' : '桌面连接中断，请重连。'));
      });
      client.addEventListener('securityfailure', () => {
        if (active()) session.reason = '远程桌面认证失败，请检查连接设置。';
      });
      client.addEventListener('credentialsrequired', async event => {
        if (!active()) return;
        const types = event.detail?.types;
        if (typeof options.askPassword !== 'function' || session.prompted ||
            types?.length !== 1 || types[0] !== 'password') {
          close('此桌面要求的认证方式不受支持。');
          return;
        }
        session.prompted = true;
        timeout(120000);
        report('等待桌面密码…');
        try {
          const password = await options.askPassword();
          if (!active()) return;
          if (typeof password !== 'string' || !password) {
            close('已取消连接');
            return;
          }
          timeout(20000);
          report('正在验证桌面密码…');
          session.credentials = { password };
          client.sendCredentials(session.credentials);
        } catch {
          if (active()) close('远程桌面认证未完成。');
        }
      });
    } catch {
      if (active()) close('无法连接桌面，请检查主机状态后重连。');
    }
  }

  const controller = {
    disconnect: () => close('已断开'),
    reconnect,
    sendCAD() {
      if (current?.online) {
        current.client.sendCtrlAltDel();
        current.client.focus({ preventScroll: true });
      }
    },
  };
  reconnect();
  return controller;
};
