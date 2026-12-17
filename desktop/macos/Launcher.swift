import AppKit

@main
final class Launcher: NSObject, NSApplicationDelegate {
    private var busy = false
    private var triedInstall = false
    private var progress: NSPanel?
    private let worker = DispatchQueue(label: "meadowvm.launch", qos: .userInitiated)
    private let core = LaunchCore(binary: Bundle.main.bundleURL.appendingPathComponent("Contents/Resources/meadowvm"))

    static func main() {
        let app = NSApplication.shared
        let delegate = Launcher()
        app.setActivationPolicy(.accessory)
        app.delegate = delegate
        withExtendedLifetime(delegate) {app.run()}
    }

    func applicationDidFinishLaunching(_ note: Notification) {start()}

    func applicationShouldHandleReopen(_ app: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if !busy {start()}
        else if let panel = progress {panel.orderFrontRegardless()}
        return true
    }

    private func start(automaticPort: Bool = false) {
        guard !busy else {return}
        busy = true
        worker.async {
            let result = self.core.launch(automaticPort: automaticPort)
            DispatchQueue.main.async {self.handle(result)}
        }
    }

    @discardableResult
    private func prompt(_ title: String, _ body: String, action: String? = nil) -> Bool {
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.messageText = title
        alert.informativeText = body
        alert.alertStyle = .warning
        if let label = action {alert.addButton(withTitle: label)}
        let close = alert.addButton(withTitle: action == nil ? "知道了" : "取消")
        close.keyEquivalent = "\u{1b}"
        return alert.runModal() == .alertFirstButtonReturn && action != nil
    }

    private func handle(_ result: LaunchCore.Outcome) {
        switch result {
        case .open(let link):
            // Let Launch Services open the validated loopback URL in the default browser.
            NSWorkspace.shared.open(link, configuration: NSWorkspace.OpenConfiguration()) { app, _ in
                DispatchQueue.main.async {
                    if app == nil {self.prompt("无法打开浏览器", "请设置默认浏览器，再次打开 MeadowVM。")}
                    NSApp.terminate(nil)
                }
            }
            return
        case .portBusy(let port):
            if prompt("本机端口 \(port) 已被占用", "MeadowVM 可以改用一个空闲端口。控制台仍然只允许这台 Mac 访问，其他程序会继续运行。", action:"换用空闲端口") {
                busy = false
                start(automaticPort:true)
                return
            }
        case .missingQEMU:
            if !triedInstall, let brew = LaunchCore.brew {
                if prompt("还需要 QEMU", "MeadowVM 通过 QEMU 运行云主机。是否使用此 Mac 已有的 Homebrew 安装 QEMU、swtpm 及所需依赖？安装完成后将自动打开控制台。", action:"安装 QEMU 和 swtpm") {
                    install(brew)
                    return
                }
            } else if LaunchCore.brew == nil {
                if prompt("这台 Mac 还缺少虚拟化组件", "请先安装 Homebrew，然后重新打开 MeadowVM。它可以代你安装虚拟化组件 QEMU。", action:"查看 Homebrew 安装说明") {
                    NSWorkspace.shared.open(URL(string:"https://brew.sh/")!)
                }
            } else {
                prompt("QEMU 组件仍不完整", "请确认 Homebrew 的 QEMU 和固件已完整安装，修复后重新打开 MeadowVM。")
            }
        case .missingSSH:
            prompt("缺少 SSH 客户端", "请恢复 macOS 随附的 OpenSSH 客户端和密钥生成工具，然后重新打开 MeadowVM。")
        case .invalidBundle:
            prompt("无法运行 MeadowVM", "应用里的程序可能不完整，或不支持这台 Mac 的处理器。请使用与本机架构匹配的 MeadowVM 应用。")
        case .invalidResponse:
            prompt("控制台地址无效", "没有收到有效的本机登录地址，未打开任何页面。请确认应用和本机服务版本匹配。")
        case .failed:
            prompt("MeadowVM 未能启动", "请确认当前账户可以访问自己的数据目录。默认启动日志位于 ~/.meadowvm/server.log。")
        }
        NSApp.terminate(nil)
    }

    private func install(_ brew: URL) {
        triedInstall = true
        let panel = NSPanel(contentRect: NSRect(x:0,y:0,width:365,height:112), styleMask:[.titled], backing:.buffered, defer:false)
        panel.title = "MeadowVM"
        panel.isReleasedWhenClosed = false
        panel.hidesOnDeactivate = false
        let label = NSTextField(labelWithString: "正在安装 QEMU 和 swtpm，完成后将打开控制台。")
        label.frame = NSRect(x:25,y:60,width:320,height:24)
        let bar = NSProgressIndicator(frame:NSRect(x:25,y:25,width:315,height:18))
        bar.style = .bar
        bar.isIndeterminate = true
        bar.startAnimation(nil)
        panel.contentView?.addSubview(label)
        panel.contentView?.addSubview(bar)
        panel.center()
        panel.makeKeyAndOrderFront(nil)
        progress = panel
        worker.async {
            let ok = self.core.installQEMU(with: brew)
            DispatchQueue.main.async {
                self.progress?.close()
                self.progress = nil
                if ok {
                    self.busy = false
                    self.start()
                } else {
                    self.prompt("QEMU 安装未完成", "请检查网络连接、磁盘空间和 Homebrew 是否可用，再重新打开 MeadowVM。")
                    NSApp.terminate(nil)
                }
            }
        }
    }
}
