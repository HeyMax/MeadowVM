import AppKit
import SwiftUI
import Virtualization

@main
@MainActor
struct PanelProbe {
    static func main() {
        umask(0o077)
        let app = NSApplication.shared
        app.setActivationPolicy(.prohibited)
        Task { @MainActor in
            do {
                try await checks()
                exit(0)
            } catch {
                print("FAIL", error)
                exit(1)
            }
        }
        app.run()
    }
    static func pause() async throws { try await Task.sleep(nanoseconds: 300_000_000) }
    static func checks() async throws {
        guard let raw = ProcessInfo.processInfo.environment["MEADOWVM_HOME"], !raw.isEmpty else {
            throw GuestError("需要隔离 HOME")
        }
        let store = GuestStore()
        let work = store.home.deletingLastPathComponent()
        guard work.lastPathComponent.hasPrefix("ui."),
            work.deletingLastPathComponent().lastPathComponent == ".local",
            store.home.lastPathComponent == "private",
            !FileManager.default.fileExists(atPath: store.home.path)
        else { throw GuestError("拒绝访问非临时数据目录") }
        let controller = GuestController(store)
        let window = NSPanel(
            contentRect: NSRect(x: -5000, y: -5000, width: 760, height: 690),
            styleMask: [.borderless, .nonactivatingPanel], backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
        window.appearance = NSAppearance(named: .aqua)
        let view = NSHostingView(
            rootView: GuestWindow(model: controller).background(Color(nsColor: .windowBackgroundColor)))
        window.contentView = view
        window.setContentSize(NSSize(width: 760, height: 690))
        // The window is never shown, activated, ordered to front, or made key.
        func render(_ label: String) throws {
            guard !window.isVisible, !window.isKeyWindow, !NSApp.isActive else {
                throw GuestError("窗口状态不安全")
            }
            view.layoutSubtreeIfNeeded()
            window.displayIfNeeded()
            guard let rep = view.bitmapImageRepForCachingDisplay(in: view.bounds) else {
                throw GuestError("没有渲染缓冲")
            }
            view.cacheDisplay(in: view.bounds, to: rep)
            try rep.representation(using: .png, properties: [:])?.write(
                to: work.appendingPathComponent(label + ".png"))
        }
        func controls() -> [String: NSControl] {
            var entries = [String: NSControl]()
            func visit(_ item: NSView) {
                if let control = item as? NSControl, let key = control.identifier?.rawValue,
                    key.hasPrefix("guest-")
                {
                    entries[key] = control
                }
                if let network = item as? NSSwitch { entries["guest-network"] = network }
                item.subviews.forEach(visit)
            }
            visit(view)
            return entries
        }
        func press(_ title: String) throws {
            guard
                [
                    "guest-network", "guest-query", "guest-refresh", "guest-recover", "guest-change-network",
                    "guest-cancel-network", "guest-save-network",
                ].contains(title)
            else {
                throw GuestError("测试禁止安装、授权和开机")
            }
            guard let control = controls()[title], control.isEnabled else {
                throw GuestError("缺少可用控件 " + title)
            }
            if let b = control as? NSButton {
                b.performClick(nil)
            } else if let sw = control as? NSSwitch {
                sw.performClick(nil)
            }
        }
        try await pause()
        try render("initial")
        print("UI", view.frame, controls().keys.sorted())
        guard controller.info.available else { throw GuestError(controller.info.reason) }
        guard !controller.license, !controller.canInstall else { throw GuestError("许可误启用") }
        guard controller.network else { throw GuestError("新建未默认选择 NAT") }
        try press("guest-network")
        try await pause()
        guard !controller.network else { throw GuestError("无法选择隔离") }
        try render("isolated")
        try press("guest-refresh")
        try await pause()
        guard !controller.network else { throw GuestError("刷新丢失显式隔离选择") }
        try press("guest-network")
        try await pause()
        guard controller.network else { throw GuestError("无法重新选择 NAT") }
        try render("nat")
        guard !FileManager.default.fileExists(atPath: store.home.path) else { throw GuestError("只读阶段写入了目录") }
        guard controls()["guest-install"]?.isEnabled == false else { throw GuestError("安装入口未经同意已启用") }
        print("PASS: native controls, isolation and refresh")
        defer { try? FileManager.default.removeItem(at: store.home) }
        let lease = try store.acquire()
        try store.publish(Activity(phase: "install", version: "test", progress: 0.4, error: ""))
        try press("guest-refresh")
        try await pause()
        guard controller.heldElsewhere && !controller.canChange else { throw GuestError("互斥状态异常") }
        guard controller.info.installing, controller.info.phase == "install", controller.info.progress == 0.4
        else { throw GuestError("另一个会话的进度未显示") }
        try render("install-progress")
        try store.publish(Activity(phase: "download", version: "test", progress: 0.16, error: ""))
        try press("guest-refresh")
        try await pause()
        guard controller.info.phase == "download", controller.info.progress == 0.16 else {
            throw GuestError("另一个会话的进度未刷新")
        }
        try render("download-progress")
        let fragment = store.root.appendingPathComponent(
            ".restore-" + String(repeating: "a", count: 64) + ".partial")
        try Data("partial test".utf8).write(to: fragment)
        let local = store.root.appendingPathComponent("Restore-" + UUID().uuidString + ".ipsw")
        try Data("test fixture".utf8).write(to: local)
        let linked = store.root.appendingPathComponent("Restore-" + UUID().uuidString + ".ipsw")
        try FileManager.default.createSymbolicLink(at: linked, withDestinationURL: local)
        let cache = try store.recoveryImages()
        guard cache.count == 1 else { throw GuestError("恢复列表不符合预期") }
        try Data("replacement".utf8).write(to: local, options: .atomic)
        do {
            try cache[0].revalidate()
            throw CocoaError(.fileReadCorruptFile)
        } catch is GuestError {}
        guard SpaceCheck(available: 10 * GiB, downloads: true).low,
            !SpaceCheck(available: 80 * GiB, downloads: false).low,
            SpaceCheck(available: 80 * GiB, downloads: true).low
        else { throw GuestError("容量检查失败") }
        try lease.close()
        try press("guest-refresh")
        try await pause()
        guard !controller.heldElsewhere, controller.hasFragments, controller.cached.count == 1,
            controller.problem.contains("中断")
        else { throw GuestError("上次中断后未展示恢复入口") }
        try render("recovery")
        try press("guest-recover")
        for _ in 0..<50 {
            try await pause()
            if controller.phase == .idle { break }
        }
        guard !controller.problem.isEmpty, controller.phase == .idle, controller.selected == nil,
            controller.machine == nil, !controller.license,
            controls()["guest-install"]?.isEnabled == false
        else { throw GuestError("损坏的 IPSW 未被拦截") }
        try render("rejected")
        print(
            "PASS: contention, interrupted install, cached-file filtering, replacement detection, storage thresholds, invalid IPSW"
        )
        let fixture = try NetworkFixture(work: work)
        defer { try? FileManager.default.removeItem(at: fixture.store.home) }
        let installed = GuestController(fixture.store)
        let before = try Data(contentsOf: fixture.store.manifest)
        view.rootView = GuestWindow(model: installed).background(Color(nsColor: .windowBackgroundColor))
        try await pause()
        guard installed.info.installed, !installed.network, installed.machine == nil else {
            throw GuestError("旧配置被更改")
        }
        try render("legacy-offline")
        try press("guest-change-network")
        try await pause()
        guard installed.networkConfirmation == fixture.old, controls()["guest-start"]?.isEnabled == false
        else { throw GuestError("网络确认时必须禁止启动") }
        try render("confirm-nat")
        try press("guest-cancel-network")
        try await pause()
        guard try Data(contentsOf: fixture.store.manifest) == before, !installed.network else {
            throw GuestError("取消后配置有变化")
        }
        try press("guest-change-network")
        try await pause()
        let owner = try fixture.store.acquire()
        try press("guest-save-network")
        try await pause()
        guard !installed.problem.isEmpty, !installed.network,
            try Data(contentsOf: fixture.store.manifest) == before
        else { throw GuestError("并发保护失效") }
        try owner.close()
        try press("guest-refresh")
        try await pause()
        for connected in [true, false] {
            try press("guest-change-network")
            try await pause()
            try press("guest-save-network")
            try await pause()
            guard let updated = try fixture.store.record(), (updated.mac != nil) == connected,
                installed.network == connected, installed.machine == nil,
                controls()["guest-start"]?.isEnabled == true
            else { throw GuestError("关机网络设置未保存") }
            try render(connected ? "saved-nat" : "saved-isolated")
        }
        print(
            "PASS: offline installed panel, NAT confirmation, cancellation, concurrent lease refusal, NAT and isolation persistence, no VM"
        )
        guard CommandLine.arguments.contains("--catalog") else { return }
        view.rootView = GuestWindow(model: controller).background(Color(nsColor: .windowBackgroundColor))
        try await pause()
        try press("guest-query")
        for _ in 0..<140 {
            try await pause()
            if controller.phase == .idle { break }
        }
        guard let image = controller.selected, DownloadGuard.allowed(image.url),
            controller.canInstall == false, controls()["guest-install"]?.isEnabled == false,
            !controller.license, controller.machine == nil
        else { throw GuestError("查询或许可检查失败。" + controller.problem) }
        try render("catalog")
        print("PASS: metadata only", image.descriptionForUser, image.url.host ?? "")
        let spec = try GuestConfiguration.suggested(for: image, network: false)
        let scratch = GuestStore(home: work.appendingPathComponent("fixture"))
        guard !FileManager.default.fileExists(atPath: scratch.home.path) else { throw GuestError("测试目录已存在") }
        let lock = try scratch.acquire()
        defer {
            try? lock.close()
            try? FileManager.default.removeItem(at: scratch.home)
        }
        try scratch.allocate(spec)
        let config = try GuestConfiguration.configuration(spec, store: scratch, installing: true)
        guard config.networkDevices.isEmpty, config.graphicsDevices.count == 1,
            config.storageDevices.count == 1
        else {
            throw GuestError("设备配置异常")
        }
        try scratch.commit(spec)
        guard let saved = try scratch.record(), saved.hardware == spec.hardware,
            saved.identifier == spec.identifier
        else {
            throw GuestError("硬件记录异常")
        }
        let startup = try GuestConfiguration.configuration(saved, store: scratch, installing: false)
        guard startup.cpuCount == spec.cpu, startup.memorySize == spec.memory,
            let platform = startup.platform as? VZMacPlatformConfiguration,
            platform.machineIdentifier.dataRepresentation == spec.identifier,
            platform.auxiliaryStorage?.url.lastPathComponent == "AuxiliaryStorage"
        else {
            throw GuestError("启动配置不一致")
        }
        let idleMachine = VZVirtualMachine(configuration: startup, queue: .main)
        let screen = VZVirtualMachineView(frame: NSRect(x: 0, y: 0, width: 760, height: 480))
        screen.virtualMachine = idleMachine
        screen.automaticallyReconfiguresDisplay = true
        guard idleMachine.state == .stopped, screen.virtualMachine === idleMachine else {
            throw GuestError("显示组件连接异常")
        }
        screen.virtualMachine = nil
        print(
            "PASS: Apple hardware model, validate() on new/reopened fixture, stable identity and VZVirtualMachineView attachment. Machine remains stopped."
        )
        try lock.close()
        let initialLaunch = GuestController(scratch)
        view.rootView = GuestWindow(model: initialLaunch).background(Color(nsColor: .windowBackgroundColor))
        try await pause()
        guard controls()["guest-start"]?.isEnabled == true,
            initialLaunch.machine == nil, !initialLaunch.license
        else { throw GuestError("首次启动按钮状态异常") }
        try render("fixture-first-start")
        print("PASS: first-launch presentation with simulated installed metadata")

    }
}
