// Test-only mount adapter, served by the Playwright request interceptor.
// Production builds only embed assets in the top-level web directory.
globalThis.viewerStats = { mounts: 0, disconnects: 0, cad: 0, reconnects: 0 };
globalThis.attachDesktop = (parent, options) => {
  const stats = globalThis.viewerStats;
  stats.mounts++;
  const canvas = document.createElement('canvas');
  canvas.width = 960;
  canvas.height = 540;
  canvas.tabIndex = 0;
  const pen = canvas.getContext('2d');
  const sky = pen.createLinearGradient(0, 0, 940, 550);
  sky.addColorStop(0, '#0e3d45');
  sky.addColorStop(1, '#277958');
  pen.fillStyle = sky;
  pen.fillRect(0, 0, 960, 540);
  pen.textAlign = 'center';
  pen.fillStyle = '#dddddd';
  pen.font = '24px sans-serif';
  pen.fillText('模拟桌面  /  UI TEST', 480, 276);
  parent.append(canvas);
  const connect = async () => {
    const data = await options.request();
    options.onStatus(data.ticket === 'test-viewer' ? '已连接' : '模拟失败', data.ticket === 'test-viewer');
  };
  connect();
  return {
    disconnect() {
      stats.disconnects++;
      options.onStatus('断开', false);
    },
    sendCAD() {
      stats.cad++;
    },
    reconnect() {
      stats.reconnects++;
      connect();
    },
  };
};
