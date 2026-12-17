import AppKit
import SwiftUI
import Virtualization

struct GuestScreen: NSViewRepresentable {
    let machine: VZVirtualMachine
    func makeNSView(context: Context) -> VZVirtualMachineView {
        let view = VZVirtualMachineView()
        view.capturesSystemKeys = false
        view.automaticallyReconfiguresDisplay = true
        view.virtualMachine = machine
        return view
    }
    func updateNSView(_ view: VZVirtualMachineView, context: Context) {
        if view.virtualMachine !== machine { view.virtualMachine = machine }
    }
    static func dismantleNSView(_ view: VZVirtualMachineView, coordinator: ()) {
        view.virtualMachine = nil
    }
}

struct GuestWindow: View {
    @ObservedObject var model: GuestController
    private let accent = Color(red: 0.09, green: 0.46, blue: 0.34)
    private var hasRoot: Bool { FileManager.default.fileExists(atPath: model.store.root.path) }
    private var operation: Bool { model.phase == .download || model.phase == .install }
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
                Text(model.guestSummary).multilineTextAlignment(.trailing)
            }
            Divider()
            HStack {
                Text("网络").foregroundStyle(.secondary)
                Spacer()
                if model.info.installed {
                    Text(model.network ? "NAT · 允许出站" : "隔离 · 无网卡")
                } else {
                    Toggle("允许客机使用 NAT", isOn: $model.network)
                        .toggleStyle(.switch).controlSize(.small)
                        .disabled(!model.canChange)
                }
            }
            if model.network {
                Text("仅在可信环境使用。NAT 允许访问外网、局域网及宿主机。")
                    .foregroundStyle(.orange).font(.callout)
            } else {
                Text("默认隔离客机。下载与安装验证可能由宿主机访问 Apple。")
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
            }
            description
            if !model.info.installed && !operation && model.info.available {
                HStack(spacing: 12) {
                    Button {
                        model.pick()
                    } label: {
                        Label("选择本机 IPSW", systemImage: "folder")
                    }
                    Button {
                        model.check()
                    } label: {
                        Label("查询 Apple 最新兼容版本", systemImage: "magnifyingglass")
                    }
                    if model.phase == .looking { ProgressView().controlSize(.small) }
                }
                .disabled(!model.canChange).controlSize(.large)
            }
            if let image = model.selected, !model.info.installed {
                VStack(alignment: .leading, spacing: 5) {
                    Text(image.descriptionForUser).bold()
                    Text(selectedRemote ? "来源 · \(image.url.host ?? "Apple")" : image.url.lastPathComponent)
                        .lineLimit(2).textSelection(.enabled).foregroundStyle(.secondary)
                }
            }
            if !model.info.installed && !operation && model.info.available {
                Text("系统盘上限 64 GiB，按实际写入占用空间。使用本机映像建议预留 64 GiB；另需下载时建议预留 90 GiB。")
                    .font(.callout).foregroundStyle(.secondary)
                HStack {
                    Toggle("我已阅读并接受适用的 Apple 软件许可，且有权在此安装。", isOn: $model.license)
                        .disabled(!model.canChange || model.selected == nil)
                    Spacer()
                    Button("查看许可") { model.licensePage() }.buttonStyle(.link)
                }
            }
            if operation {
                let label = model.phase == .download ? "下载恢复映像" : "安装系统"
                HStack {
                    Text(label).bold()
                    Spacer()
                    if model.fraction > 0 { Text("\(Int(model.fraction*100))%").monospacedDigit() }
                }
                if model.fraction > 0 {
                    ProgressView(value: model.fraction)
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
                    Button("启动 macOS") { model.start() }.disabled(!model.canChange)
                } else if model.info.available && !operation {
                    Button(selectedRemote ? "下载并安装…" : "开始安装…") { model.confirmInstall() }
                        .disabled(!model.canChange || !model.license || model.selected == nil)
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
                        Button("请求关机") { model.requestStop() }.disabled(model.phase != .running)
                    }.padding(13)
                    Divider()
                    GuestScreen(machine: vm).frame(maxWidth: .infinity, maxHeight: .infinity)
                        .background(.black)
                }
            } else {
                ScrollView { preparation.frame(maxWidth: .infinity) }
            }
        }.frame(minWidth: 655, minHeight: 510)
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
        let rect = NSRect(x: 0, y: 0, width: 730, height: 655)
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
