import AppKit
import SwiftUI
import Virtualization

// Keep critical controls as real AppKit buttons with stable accessibility IDs.
struct GuestButton: NSViewRepresentable {
    let id: String
    let label: String
    var icon: String? = nil
    var primary = false
    let action: () -> Void
    final class Target: NSObject {
        var action: (() -> Void)?
        @objc func activate() { action?() }
    }
    func makeCoordinator() -> Target { Target() }
    func makeNSView(context: Context) -> NSButton {
        let b = NSButton(title: label, target: context.coordinator, action: #selector(Target.activate))
        b.identifier = NSUserInterfaceItemIdentifier(id)
        b.setAccessibilityIdentifier(id)
        b.bezelStyle = .rounded
        b.setContentHuggingPriority(.required, for: .horizontal)
        b.setContentCompressionResistancePriority(.required, for: .horizontal)
        return b
    }
    func updateNSView(_ b: NSButton, context: Context) {
        context.coordinator.action = action
        b.title = label
        b.isEnabled = context.environment.isEnabled
        b.controlSize = context.environment.controlSize == .large ? .large : .regular
        b.image = icon.flatMap { NSImage(systemSymbolName: $0, accessibilityDescription: nil) }
        b.imagePosition = b.image == nil ? .noImage : .imageLeading
        b.bezelColor = primary && b.isEnabled ? NSColor.systemGreen : nil
    }
}

struct GuestScreen: NSViewRepresentable {
    let machine: VZVirtualMachine
    let captureKeys: Bool
    func makeNSView(context: Context) -> VZVirtualMachineView {
        let view = VZVirtualMachineView()
        view.capturesSystemKeys = captureKeys
        view.automaticallyReconfiguresDisplay = true
        view.virtualMachine = machine
        DispatchQueue.main.async { [weak view] in
            guard let view, let window = view.window, window.isKeyWindow else { return }
            window.makeFirstResponder(view)
        }
        return view
    }
    func updateNSView(_ view: VZVirtualMachineView, context: Context) {
        if view.virtualMachine !== machine { view.virtualMachine = machine }
        view.capturesSystemKeys = captureKeys
    }
    static func dismantleNSView(_ view: VZVirtualMachineView, coordinator: ()) {
        view.capturesSystemKeys = false
        view.virtualMachine = nil
    }
}

struct GuestWindow: View {
    @ObservedObject var model: GuestController
    private let accent = Color(red: 0.09, green: 0.46, blue: 0.34)
    private var hasRoot: Bool { FileManager.default.fileExists(atPath: model.store.root.path) }
    private var externalInstall: Bool { model.heldElsewhere && model.info.installing }
    private var operation: Bool { model.phase == .download || model.phase == .install || externalInstall }
    private var selectedRemote: Bool { model.selected?.url.isFileURL == false }
    @ViewBuilder var description: some View {
        VStack(alignment: .leading, spacing: 11) {
            HStack {
                Text("宿主机").foregroundStyle(.secondary)
                Spacer()
                Text(model.hardwareSummary).monospacedDigit()
            }
            Divider()
            HStack {
                Text("可用空间").foregroundStyle(.secondary)
                Spacer()
                Text("\(model.availableSpace/GiB) GiB").monospacedDigit()
            }
            Divider()
            HStack {
                Text("虚拟机").foregroundStyle(.secondary)
                Spacer()
                Text(externalInstall ? "安装时确定" : model.guestSummary).multilineTextAlignment(.trailing)
            }
            Divider()
            HStack {
                Text("网络").foregroundStyle(.secondary)
                Spacer()
                if externalInstall {
                    Text("沿用已确认的配置")
                } else if model.info.installed {
                    Text(model.network ? "NAT · 联网" : "隔离 · 无网卡")
                    if model.networkConfirmation == nil {
                        GuestButton(id: "guest-change-network", label: model.network ? "切换到隔离…" : "启用联网…") {
                            model.proposeNetworkChange()
                        }.disabled(!model.canChange)
                    }
                } else {
                    Toggle(model.network ? "NAT · 联网" : "隔离 · 无网卡", isOn: $model.network)
                        .toggleStyle(.switch).controlSize(.small)
                        .disabled(!model.canChange)
                        .accessibilityLabel("允许客机通过 NAT 联网")
                        .accessibilityIdentifier("guest-network")
                }
            }
            if externalInstall {
                Text("请保持主机接通电源，等待安装完成。").foregroundStyle(.secondary).font(.callout)
            } else if let original = model.networkConfirmation {
                let connecting = original.mac == nil
                Text(
                    connecting
                        ? "下次启动时允许客机访问外网、局域网及宿主机。请仅在可信网络使用 NAT。"
                        : "下次启动时将不配置网卡。客机将无法访问外网、局域网或宿主机。"
                )
                .foregroundStyle(connecting ? Color.orange : Color.secondary).font(.callout)
                .fixedSize(horizontal: false, vertical: true)
                HStack {
                    Spacer()
                    GuestButton(id: "guest-cancel-network", label: "取消") { model.cancelNetworkChange() }
                    GuestButton(id: "guest-save-network", label: connecting ? "确认联网" : "确认隔离", primary: true)
                    {
                        model.confirmNetworkChange()
                    }.disabled(!model.canChange)
                }
            } else if model.network {
                Text("仅在可信环境使用。NAT 允许访问外网、局域网及宿主机。")
                    .foregroundStyle(.orange).font(.callout)
            } else {
                Text(model.info.installed ? "客机保持离线，不配置网卡。" : "客机保持离线。下载与安装验证可能由宿主机访问 Apple。")
                    .foregroundStyle(.secondary).font(.callout)
            }
        }
        .padding(18)
        .background(.quaternary.opacity(0.5), in: RoundedRectangle(cornerRadius: 14))
    }

    @ViewBuilder var preparation: some View {
        VStack(alignment: .leading, spacing: 18) {
            HStack(spacing: 14) {
                Image(systemName: "macwindow.on.rectangle")
                    .font(.system(size: 29, weight: .medium)).foregroundStyle(.white)
                    .frame(width: 55, height: 55).background(accent, in: RoundedRectangle(cornerRadius: 15))
                VStack(alignment: .leading, spacing: 3) {
                    Text("macOS 实验环境").font(.system(size: 23, weight: .semibold))
                    Text(model.info.installed ? model.info.version : "使用 Apple 原生虚拟化，在本机保留一台独立的 Mac。")
                        .foregroundStyle(.secondary)
                }
                Spacer()
                if hasRoot { Button("查看文件") { model.reveal() }.buttonStyle(.link) }
                GuestButton(id: "guest-refresh", label: "刷新", icon: "arrow.clockwise") { model.reload() }
                    .disabled(model.phase != .idle)
                    .help("重新检查环境、已下载的映像和可用空间")
                    .accessibilityLabel("重新检查")
                    .accessibilityIdentifier("guest-refresh")
            }
            description
            if !model.info.installed && !operation && model.info.available {
                if model.hasFragments && model.selected == nil {
                    Label("有未完成的下载。重新查询并确认同一版本后，将校验并续传可用片段。", systemImage: "arrow.down.circle")
                        .foregroundStyle(.secondary).font(.callout).fixedSize(
                            horizontal: false, vertical: true)
                }
                if !model.cached.isEmpty && model.selected == nil {
                    VStack(alignment: .leading, spacing: 9) {
                        Label("发现之前下载的 IPSW", systemImage: "arrow.counterclockwise.circle").font(.headline)
                        Text("重新检查后可用于全新安装。上次的安装文件会保留。")
                            .font(.callout).foregroundStyle(.secondary)
                        ForEach(model.cached.prefix(3)) { file in
                            HStack {
                                Text(file.timestamp + " · " + file.size).monospacedDigit().help(file.id)
                                Spacer()
                                GuestButton(id: "guest-recover", label: "检查并使用") { model.useCached(file) }
                                    .disabled(!model.canChange)
                                    .accessibilityIdentifier("guest-recover")
                            }
                        }
                    }.padding(14).background(accent.opacity(0.08), in: RoundedRectangle(cornerRadius: 12))
                }
                HStack(spacing: 12) {
                    Button {
                        model.pick()
                    } label: {
                        Label("选择本机 IPSW", systemImage: "folder")
                    }.accessibilityIdentifier("guest-select")
                    GuestButton(id: "guest-query", label: "查询 Apple 最新兼容版本", icon: "magnifyingglass") {
                        model.check()
                    }
                    if model.phase == .looking { ProgressView().controlSize(.small) }
                }
                .disabled(!model.canChange).controlSize(.large)
            }
            if let image = model.selected, !model.info.installed {
                VStack(alignment: .leading, spacing: 5) {
                    Text(image.descriptionForUser).bold()
                    Text(
                        selectedRemote
                            ? "Apple 官方 · \(image.url.host ?? "Apple")"
                            : "本机 IPSW · \(model.selection?.size ?? "")"
                    )
                    .foregroundStyle(.secondary)
                    if let file = model.selection {
                        Text(file.url.path).lineLimit(2).truncationMode(.middle)
                            .font(.callout).foregroundStyle(.secondary).textSelection(.enabled)
                    }
                }
            }
            if !model.info.installed && !operation && model.info.available {
                if model.selected != nil {
                    Text(model.space.advice).font(.callout).foregroundStyle(
                        model.space.low ? Color.orange : Color.secondary)
                } else {
                    Text("本机 IPSW 建议预留 64 GiB，从 Apple 下载并安装建议预留 90 GiB。")
                        .font(.callout).foregroundStyle(.secondary)
                }
                HStack {
                    Toggle("我已阅读并接受适用的 Apple 软件许可，且有权在此安装。", isOn: $model.license)
                        .disabled(!model.canChange || model.selected == nil)
                        .accessibilityIdentifier("guest-license")
                    Spacer()
                    Button("查看许可") { model.licensePage() }.buttonStyle(.link)
                }
            }
            if model.info.installed && model.phase == .idle {
                VStack(alignment: .leading, spacing: 5) {
                    Label("启动与关机", systemImage: "desktopcomputer").font(.headline)
                    Text("首次启动时请完成设置助理。点击客机桌面即可输入文字，退出前请先在客机内关机。")
                        .foregroundStyle(.secondary).font(.callout)
                }
            }
            if operation {
                let downloading =
                    model.phase == .download || (externalInstall && model.info.phase == "download")
                let label = downloading ? "下载恢复映像" : "安装系统"
                let progress = externalInstall ? model.info.progress : model.fraction
                if externalInstall {
                    Text(model.info.version + " · 已在本机开始，此窗口仅显示进度。").foregroundStyle(.secondary)
                }
                HStack {
                    Text(label).bold()
                    Spacer()
                    if progress > 0 { Text("\(Int(progress*100))%").monospacedDigit() }
                }
                if progress > 0 {
                    ProgressView(value: progress)
                } else {
                    ProgressView().progressViewStyle(.linear)
                }
            }
            if !model.problem.isEmpty {
                Label(model.problem, systemImage: "exclamationmark.triangle")
                    .foregroundStyle(.orange).textSelection(.enabled).fixedSize(
                        horizontal: false, vertical: true)
            }
            if !model.message.isEmpty {
                Text(model.message).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            }
            Divider()
            HStack {
                Text("MeadowVM · Apple Silicon").font(.callout).foregroundStyle(.secondary)
                Spacer()
                if model.phase == .download {
                    Button("取消下载") { model.cancelDownload() }
                } else if model.info.installed {
                    GuestButton(id: "guest-start", label: "启动 macOS", primary: true) { model.start() }
                        .disabled(!model.canChange || model.networkConfirmation != nil)
                        .accessibilityIdentifier("guest-start")
                } else if model.info.available && !operation {
                    GuestButton(
                        id: "guest-install", label: selectedRemote ? "下载并安装…" : "开始安装…", primary: true
                    ) { model.confirmInstall() }
                    .disabled(!model.canInstall)
                    .accessibilityIdentifier("guest-install")
                }
            }
            .controlSize(.large).buttonStyle(.borderedProminent).tint(accent)
        }.frame(maxWidth: 610).padding(30)
    }

    var body: some View {
        Group {
            if let vm = model.machine, model.phase == .running || model.phase == .stopping {
                VStack(spacing: 0) {
                    HStack(spacing: 12) {
                        Label("macOS", systemImage: "desktopcomputer").bold()
                        Circle().fill(.green).frame(width: 7, height: 7)
                        Text(
                            !model.problem.isEmpty
                                ? model.problem : (model.message.isEmpty ? "运行中" : model.message)
                        )
                        .foregroundStyle(.secondary).lineLimit(2)
                        Spacer()
                        Toggle("捕获系统快捷键", isOn: $model.captureKeys).toggleStyle(.switch).controlSize(.small)
                            .help("打开后将系统快捷键发送给客机。关闭可恢复主机快捷键。")
                        Button {
                            NSApp.keyWindow?.toggleFullScreen(nil)
                        } label: {
                            Image(systemName: "arrow.up.left.and.arrow.down.right")
                        }
                        .help("切换全屏").accessibilityLabel("切换全屏")
                        Button("请求关机") { model.requestStop() }.disabled(model.phase != .running)
                    }.padding(13)
                    Divider()
                    GuestScreen(machine: vm, captureKeys: model.captureKeys).frame(
                        maxWidth: .infinity, maxHeight: .infinity
                    )
                    .background(.black)
                }
            } else {
                GeometryReader { area in
                    ScrollView { preparation.frame(maxWidth: .infinity, minHeight: area.size.height) }
                }
            }
        }.frame(minWidth: 655, minHeight: 510)
            .task(id: model.heldElsewhere) {
                while model.heldElsewhere && !Task.isCancelled {
                    do { try await Task.sleep(nanoseconds: 3_000_000_000) } catch { return }
                    model.reload()
                }
            }
    }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, NSWindowDelegate {
    private let controller = GuestController(GuestStore())
    private var window: NSWindow!
    func applicationDidFinishLaunching(_ notification: Notification) {
        let appMenu = NSMenu()
        let item = NSMenuItem()
        item.submenu = NSMenu()
        item.submenu?.addItem(
            withTitle: "退出 macOS 实验环境", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        appMenu.addItem(item)
        NSApp.mainMenu = appMenu
        let visibleHeight = NSScreen.main?.visibleFrame.height ?? 820
        let rect = NSRect(x: 0, y: 0, width: 760, height: min(690, max(510, visibleHeight - 75)))
        window = NSWindow(
            contentRect: rect, styleMask: [.titled, .closable, .resizable, .miniaturizable],
            backing: .buffered, defer: false)
        window.title = "MeadowVM · macOS"
        window.isReleasedWhenClosed = false
        window.delegate = self
        window.contentView = NSHostingView(rootView: GuestWindow(model: controller))
        window.contentMinSize = NSSize(width: 655, height: 510)
        window.center()
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        window?.makeKeyAndOrderFront(nil)
        return true
    }
    private func mayClose() -> Bool {
        guard !controller.canClose else { return true }
        let alert = NSAlert()
        alert.messageText = "请先完成当前操作"
        let running = controller.phase == .running
        if running {
            alert.informativeText = "关闭管理窗口会中断虚拟机。请先在客机中关机，或请求正常关机。"
        } else {
            alert.informativeText =
                controller.phase == .download ? "请先取消下载，或等待安装完成。" : "管理窗口会保留，直到安装、启动或关机完成。"
        }
        alert.addButton(withTitle: "返回")
        if running { alert.addButton(withTitle: "请求关机") }
        if alert.runModal() == .alertSecondButtonReturn { controller.requestStop() }
        return false
    }
    func windowShouldClose(_ sender: NSWindow) -> Bool { mayClose() }
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        mayClose() ? .terminateNow : .terminateCancel
    }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }
}
