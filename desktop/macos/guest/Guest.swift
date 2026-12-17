import AppKit
import Foundation
import UniformTypeIdentifiers
import Virtualization

@MainActor
final class GuestController: NSObject, ObservableObject, @preconcurrency VZVirtualMachineDelegate {
    enum Phase { case idle, looking, download, install, starting, running, stopping }
    @Published var phase = Phase.idle
    @Published var info: GuestInfo
    @Published var selected: VZMacOSRestoreImage?
    @Published var network = false
    @Published var license = false
    @Published var message = ""
    @Published var problem = ""
    @Published var fraction = 0.0
    @Published var machine: VZVirtualMachine?
    @Published var availableSpace: UInt64
    let store: GuestStore
    private var lease: FileHandle?
    private var installer: VZMacOSInstaller?
    private var download: URLSessionDownloadTask?
    private var ticker: Timer?
    private var stopRequested: TimeInterval?
    private var version = ""
    private var cancelledDownload = false
    private var lastWrite: TimeInterval = 0
    private let guardDelegate = DownloadGuard()
    private lazy var session: URLSession = {
        let cfg = URLSessionConfiguration.ephemeral
        cfg.httpCookieStorage = nil
        cfg.urlCache = nil
        cfg.urlCredentialStorage = nil
        cfg.timeoutIntervalForResource = 24 * 60 * 60
        return URLSession(configuration: cfg, delegate: guardDelegate, delegateQueue: nil)
    }()

    init(_ store: GuestStore) {
        self.store = store
        info = store.status()
        availableSpace = store.freeSpace()
        super.init()
        problem = info.error
        if !info.available { problem = info.reason }
        if info.running || info.installing || (try? store.busy()) == true {
            problem = "另一个窗口正在使用此实验环境。请回到原窗口操作。"
        }
        if let record = try? store.record() {
            network = record.mac != nil
            version = record.version
        }
    }

    var occupied: Bool { phase != .idle && phase != .looking }
    var canClose: Bool { !occupied }
    var canChange: Bool {
        phase == .idle && info.available && !info.running && !info.installing
    }
    var hardwareSummary: String {
        let host = ProcessInfo.processInfo
        return "\(info.model) · \(host.activeProcessorCount) 核 · \(host.physicalMemory / GiB) GiB 内存"
    }
    var guestSummary: String {
        if let spec = try? store.record() { return specText(spec) }
        if let selected, let spec = try? GuestConfiguration.suggested(for: selected, network: network) {
            return specText(spec)
        }
        return "选择映像后根据 Apple 最低要求配置处理器和内存。"
    }
    private func specText(_ item: GuestRecord) -> String {
        "\(item.cpu) 核 · \(item.memory/GiB) GiB 内存 · \(item.disk/GiB) GiB 稀疏磁盘"
    }
    func licensePage() {
        if let url = URL(string: "https://www.apple.com/legal/sla/") { NSWorkspace.shared.open(url) }
    }
    func reveal() {
        if FileManager.default.fileExists(atPath: store.root.path) {
            NSWorkspace.shared.selectFile(nil, inFileViewerRootedAtPath: store.root.path)
        }
    }
    func pick() {
        guard canChange, !info.installed else { return }
        let panel = NSOpenPanel()
        panel.title = "选择 Apple macOS 恢复映像"
        panel.allowedContentTypes = [UTType(filenameExtension: "ipsw") ?? .data]
        panel.allowsMultipleSelection = false
        panel.canChooseDirectories = false
        guard panel.runModal() == .OK, let url = panel.url else { return }
        check(url)
    }
    func check(_ file: URL? = nil) {
        guard canChange, !info.installed else { return }
        selected = nil
        license = false
        phase = .looking
        problem = ""
        message = file == nil ? "正在向 Apple 查询兼容版本，不会下载映像…" : "正在验证映像兼容性…"
        Task {
            defer {
                phase = .idle
                availableSpace = store.freeSpace()
            }
            do {
                let image: VZMacOSRestoreImage
                if let file {
                    try checkFile(file)
                    image = try await VZMacOSRestoreImage.image(from: file)
                } else {
                    image = try await VZMacOSRestoreImage.latestSupported
                    guard DownloadGuard.allowed(image.url) else {
                        throw GuestError("Apple 返回的地址未通过校验，请改用本机 IPSW。")
                    }
                }
                _ = try GuestConfiguration.suggested(for: image, network: network)
                selected = image
                message = file == nil ? "已找到兼容版本。确认后才从 Apple 下载。" : "本机映像兼容。"
            } catch {
                problem = error.localizedDescription
                message = ""
            }
        }
    }

    private func checkFile(_ file: URL) throws {
        var s = stat()
        guard file.isFileURL, file.pathExtension.lowercased() == "ipsw",
            lstat(file.path, &s) == 0, s.st_mode & S_IFMT == S_IFREG, s.st_size > 0
        else {
            throw GuestError("请选择完整的本机 IPSW 文件，不支持符号链接。")
        }
    }

    func confirmInstall() {
        guard canChange, !info.installed, license, let image = selected else { return }
        let remote = !image.url.isFileURL
        let confirm = NSAlert()
        confirm.messageText =
            remote ? "从 Apple 下载并安装 \(image.descriptionForUser)？" : "安装 \(image.descriptionForUser)？"
        let cost = remote ? "下载可能超过 15 GB，文件将保存在实验目录。建议至少预留 90 GiB。\n" : "建议至少预留 64 GiB 可用空间。\n"
        let networking = network ? "启用 NAT 后客机可访问宿主机、局域网和外网。" : "客机不配置网卡。"
        availableSpace = store.freeSpace()
        confirm.informativeText =
            cost + "当前可用 \(availableSpace/GiB) GiB。将新建 \(guestSummary)。"
            + "\n\(networking) 安装验证可能需要由宿主机联系 Apple。所有许可需由你本人确认。"
        confirm.addButton(withTitle: remote ? "下载并安装" : "开始安装")
        confirm.addButton(withTitle: "取消")
        confirm.buttons[0].keyEquivalent = ""
        confirm.buttons[1].keyEquivalent = "\r"
        guard confirm.runModal() == .alertFirstButtonReturn else { return }
        problem = ""
        do {
            lease = try store.acquire()
            guard try store.record() == nil else { throw GuestError("已有安装，禁止覆盖。请重新打开管理窗口。") }
            version = image.descriptionForUser
            cancelledDownload = false
            fraction = 0
            let record = try GuestConfiguration.suggested(for: image, network: network)
            if remote {
                try fetch(image.url, record)
            } else {
                try install(image.url, record)
            }
        } catch { fail(error) }
    }

    private func fetch(_ url: URL, _ record: GuestRecord) throws {
        guard DownloadGuard.allowed(url) else { throw GuestError("只接受 Apple 官方 HTTPS 地址。") }
        let output = store.root.appendingPathComponent("Restore-\(UUID().uuidString).ipsw")
        phase = .download
        message = "正在从 Apple 下载恢复映像…"
        try report("download")
        let task = session.downloadTask(with: url) { [weak self] temp, response, error in
            do {
                if let error { throw error }
                guard let temp, let http = response as? HTTPURLResponse, http.statusCode == 200,
                    let final = http.url, DownloadGuard.allowed(final)
                else { throw GuestError("Apple 下载未完成。") }
                // Move before returning from the download callback. Never replace a user's IPSW.
                try FileManager.default.moveItem(at: temp, to: output)
                Task { @MainActor in
                    guard let self else { return }
                    self.download = nil
                    do {
                        let local = try await VZMacOSRestoreImage.image(from: output)
                        guard local.isSupported, local.buildVersion == record.build,
                            local.mostFeaturefulSupportedConfiguration?.hardwareModel.dataRepresentation
                                == record.hardware
                        else { throw GuestError("下载映像与已确认的版本不一致，已停止。") }
                        guard !self.cancelledDownload else { throw GuestError("已取消下载，未安装系统。") }
                        self.selected = local
                        try self.install(output, record)
                    } catch { self.fail(error) }
                }
            } catch {
                Task { @MainActor in
                    guard let self else { return }
                    self.download = nil
                    self.fail(error)
                }
            }
        }
        download = task
        task.resume()
        observe()
    }
    func cancelDownload() {
        guard phase == .download else { return }
        cancelledDownload = true
        message = "正在取消下载…"
        download?.cancel()
    }
    private func install(_ file: URL, _ record: GuestRecord) throws {
        try checkFile(file)
        guard lease != nil, try store.record() == nil else { throw GuestError("已有实验环境，未执行安装。") }
        phase = .install
        message = "正在安装 macOS，请保持 Mac 接通电源。"
        fraction = 0
        try report("install")
        try store.allocate(record)
        let vm = try GuestConfiguration.machine(record, store: store, installing: true)
        let installer = VZMacOSInstaller(virtualMachine: vm, restoringFromImageAt: file)
        machine = vm
        self.installer = installer
        observe()
        installer.install { [weak self] result in
            Task { @MainActor in
                guard let self else { return }
                self.installer = nil
                do {
                    try result.get()
                    try self.store.commit(record)
                    self.selected = nil
                    self.license = false
                    self.release(message: "安装完成。请启动虚拟机，在客机中完成设置。")
                } catch { self.fail(error) }
            }
        }
    }

    func start() {
        guard canChange, info.installed else { return }
        problem = ""
        do {
            lease = try store.acquire()
            guard let record = try store.record() else { throw GuestError("缺少已安装系统的记录。") }
            let vm = try GuestConfiguration.machine(record, store: store, installing: false)
            version = record.version
            phase = .starting
            message = "正在启动 macOS…"
            fraction = 0
            try report("starting")
            machine = vm
            vm.delegate = self
            vm.start { [weak self] result in
                guard let self, vm === self.machine else { return }
                switch result {
                case .success:
                    self.phase = .running
                    self.message = ""
                    self.publish("running")
                case .failure(let error): self.fail(error)
                }
            }
        } catch { fail(error) }
    }
    func requestStop() {
        guard phase == .running, let machine else { return }
        guard machine.canRequestStop else {
            problem = "客机目前无法接收关机请求，请用客机中的 Apple 菜单关机。"
            return
        }
        do {
            try machine.requestStop()
            stopRequested = ProcessInfo.processInfo.systemUptime
            phase = .stopping
            message = "请在客机内确认关机。系统停止前会保留窗口。"
            publish("stopping")
            observe()
        } catch { problem = error.localizedDescription }
    }
    func guestDidStop(_ virtualMachine: VZVirtualMachine) {
        if virtualMachine === machine { release(message: "虚拟机已关机。") }
    }
    func virtualMachine(_ virtualMachine: VZVirtualMachine, didStopWithError error: Error) {
        if virtualMachine === machine { fail(error) }
    }
    private func observe() {
        ticker?.invalidate()
        ticker = Timer.scheduledTimer(withTimeInterval: 0.6, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.tick() }
        }
    }
    private func tick() {
        if phase == .stopping, let t = stopRequested, ProcessInfo.processInfo.systemUptime - t >= 25 {
            phase = .running
            message = "请在客机内完成关机，或重试。"
            publish("running")
            ticker?.invalidate()
            return
        }
        if phase == .install, let installer {
            let p = min(1, max(0, installer.progress.fractionCompleted))
            fraction = p
        } else if phase == .download, let task = download {
            let size = ByteCountFormatter.string(fromByteCount: task.countOfBytesReceived, countStyle: .file)
            message = "已从 Apple 下载 \(size)"
            if task.countOfBytesExpectedToReceive > 0 {
                fraction = min(
                    1, Double(task.countOfBytesReceived) / Double(task.countOfBytesExpectedToReceive))
            }
        } else {
            return
        }
        if ProcessInfo.processInfo.systemUptime - lastWrite >= 2 {
            publish(phase == .install ? "install" : "download")
        }
    }
    private func report(_ stage: String, error: String = "") throws {
        guard lease != nil else { return }
        let value = Activity(phase: stage, version: version, progress: fraction, error: error)
        try store.publish(value)
        lastWrite = ProcessInfo.processInfo.systemUptime
    }
    private func publish(_ stage: String, error: String = "") {
        do { try report(stage, error: error) } catch { problem = "无法写入状态文件，虚拟机仍由当前窗口管理。" }
    }
    private func fail(_ error: Error) {
        let summary = error.localizedDescription
        release(message: "", failure: summary)
    }
    private func release(message: String, failure: String = "") {
        ticker?.invalidate()
        machine?.delegate = nil
        machine = nil
        installer = nil
        fraction = 0
        phase = .idle
        if lease != nil {
            publish("idle", error: failure.isEmpty ? "" : "上一次操作失败，请在原生窗口检查环境和磁盘空间。")
        }
        try? lease?.close()
        lease = nil
        info = store.status()
        availableSpace = store.freeSpace()
        problem = failure
        self.message = message
    }
}
