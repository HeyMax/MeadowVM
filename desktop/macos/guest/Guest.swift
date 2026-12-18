import AppKit
import Foundation
import UniformTypeIdentifiers
import Virtualization

@MainActor
final class GuestController: NSObject, ObservableObject, @preconcurrency VZVirtualMachineDelegate {
    enum Phase { case idle, looking, download, install, starting, running, stopping }
    @Published var phase = Phase.idle
    @Published var info: GuestInfo
    @Published private(set) var selected: VZMacOSRestoreImage?
    @Published private(set) var selection: RestoreFile?
    @Published private(set) var cached: [RestoreFile] = []
    @Published private(set) var hasFragments = false
    @Published private(set) var heldElsewhere = false
    @Published var captureKeys = false
    @Published var network = true
    @Published private(set) var networkConfirmation: GuestRecord?
    @Published var license = false
    @Published var message = ""
    @Published var problem = ""
    @Published var fraction = 0.0
    @Published var machine: VZVirtualMachine?
    @Published var availableSpace: UInt64
    let store: GuestStore
    private var displayedRecord: GuestRecord?
    private var lease: FileHandle?
    private var installationActivity: NSObjectProtocol?
    private var installer: VZMacOSInstaller?
    private var download: URLSessionDownloadTask?
    private var segmented: Task<Void, Never>?
    private var transferEpoch = UUID()
    private var ticker: Timer?
    private var stopRequested: TimeInterval?
    private var version = ""
    private var cancelledDownload = false
    private var cancelledForSpace = false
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
        reload()
    }

    var space: SpaceCheck {
        SpaceCheck(available: availableSpace, downloads: selected?.url.isFileURL == false)
    }

    func reload() {
        guard phase == .idle else { return }
        networkConfirmation = nil
        info = store.status()
        availableSpace = store.freeSpace()
        heldElsewhere = (try? store.busy()) == true
        problem = info.error
        if !info.available { problem = info.reason }
        cached = info.installed || !info.available ? [] : (try? store.recoveryImages()) ?? []
        hasFragments = !info.installed && info.available && !heldElsewhere && store.hasPartialDownload()
        if info.installed || heldElsewhere {
            selected = nil
            selection = nil
            license = false
        }
        if let selection {
            do { try selection.revalidate() } catch {
                selected = nil
                self.selection = nil
                license = false
                problem = error.localizedDescription
            }
        }
        if info.running || info.installing || heldElsewhere {
            problem = info.installing ? "" : "此实验环境正在运行，请回到已打开的窗口操作。"
        }
        displayedRecord = try? store.record()
        if let record = displayedRecord {
            network = record.mac != nil
            version = record.version
        }
    }

    var occupied: Bool { phase != .idle && phase != .looking }
    var canClose: Bool { !occupied }
    var canChange: Bool {
        phase == .idle && info.available && !info.running && !info.installing && !heldElsewhere
    }
    var canInstall: Bool {
        canChange && !info.installed && selected != nil && license && availableSpace > 0
    }

    func proposeNetworkChange() {
        guard canChange, info.installed, machine == nil, networkConfirmation == nil else { return }
        do {
            guard let record = try store.record(), record == displayedRecord, try !store.busy() else {
                throw GuestError("配置已更新或正在使用，请关机后再试。")
            }
            networkConfirmation = record
            message = ""
            problem = ""
        } catch {
            reload()
            problem = error.localizedDescription
        }
    }

    func cancelNetworkChange() { networkConfirmation = nil }

    func confirmNetworkChange() {
        guard canChange, info.installed, machine == nil, let expected = networkConfirmation else { return }
        networkConfirmation = nil
        let enabled = expected.mac == nil
        do {
            try store.setNetwork(enabled, expected: expected)
            reload()
            message = enabled ? "已保存 NAT 设置，下次启动时联网。" : "已保存隔离设置，下次启动时保持离线。"
        } catch {
            reload()
            problem = error.localizedDescription
        }
    }

    func useCached(_ capture: RestoreFile) {
        guard canChange && !info.installed && cached.contains(capture) else { return }
        do {
            try capture.revalidate()
            check(capture.url)
        } catch {
            reload()
            problem = error.localizedDescription
        }
    }

    var hardwareSummary: String {
        let host = ProcessInfo.processInfo
        return "\(info.model) · \(host.activeProcessorCount) 核 · \(host.physicalMemory / GiB) GiB 内存"
    }
    var guestSummary: String {
        if let spec = displayedRecord { return specText(spec) }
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
        selection = nil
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
                    let capture = try RestoreFile(file)
                    image = try await VZMacOSRestoreImage.image(from: file)
                    try capture.revalidate()
                    selection = capture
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
                selection = nil
                if error is GuestError {
                    problem = error.localizedDescription
                } else if file != nil {
                    problem = "无法载入此 IPSW。请选择完整、兼容的恢复映像，或查询 Apple 的最新版本。"
                } else {
                    problem = "Apple 查询未完成，请检查网络并重试。也可以选择本机 IPSW。"
                }
                message = ""
            }
        }
    }

    func confirmInstall() {
        guard canInstall, let image = selected else { return }
        reload()
        guard canInstall else { return }
        let remote = !image.url.isFileURL
        let confirm = NSAlert()
        if space.low { confirm.alertStyle = .warning }
        confirm.messageText =
            remote ? "从 Apple 下载并安装 \(image.descriptionForUser)？" : "安装 \(image.descriptionForUser)？"
        let cost = remote ? "下载可能超过 15 GB，文件将保存在实验目录。建议至少预留 90 GiB。\n" : "建议至少预留 64 GiB 可用空间。\n"
        let networking = network ? "启用 NAT 后客机可访问宿主机、局域网和外网。" : "客机不配置网卡。"
        availableSpace = store.freeSpace()
        let origin = remote ? image.url.host ?? "Apple" : image.url.path
        confirm.informativeText =
            origin + "\n" + cost + "当前可用 \(availableSpace/GiB) GiB。将新建 \(guestSummary)。"
            + "\n\(space.advice)\n\(networking) 安装验证可能需要由宿主机联系 Apple。所有许可需由你本人确认。"
        confirm.addButton(withTitle: space.low ? "空间有限，仍要继续" : remote ? "下载并安装" : "开始安装")
        confirm.addButton(withTitle: "取消")
        confirm.buttons[0].keyEquivalent = ""
        confirm.buttons[1].keyEquivalent = "\r"
        guard confirm.runModal() == .alertFirstButtonReturn else { return }
        beginInstallation(image)
    }

    // Explicit local CLI requests use the same compatibility, lease and
    // no-overwrite checks as the native panel, without synthesizing UI clicks.
    func installFromCommand(_ file: URL?, acceptAppleLicense: Bool, network: Bool) async throws {
        guard acceptAppleLicense else { throw GuestError("需要显式接受 Apple 软件许可。") }
        guard canChange, !info.installed else {
            throw GuestError(problem.isEmpty ? "已有 macOS 实验环境，拒绝覆盖。" : problem)
        }
        self.network = network
        check(file)
        while phase == .looking { try await Task.sleep(nanoseconds: 200_000_000) }
        guard let image = selected else { throw GuestError(problem) }
        guard !space.low else { throw GuestError(space.advice + " 请改用原生面板检查空间。") }
        beginInstallation(image)
    }

    private func beginInstallation(_ image: VZMacOSRestoreImage) {
        let remote = !image.url.isFileURL
        problem = ""
        do {
            if !remote {
                guard let selection else { throw GuestError("请重新选择恢复映像。") }
                try selection.revalidate()
            }
            let latest = SpaceCheck(available: store.freeSpace(), downloads: remote)
            guard latest.available > 0 && (space.low || !latest.low) else {
                throw GuestError("空间已变化，请重新核对可用容量。")
            }
            lease = try store.acquire()
            guard try store.record() == nil else { throw GuestError("已有安装，禁止覆盖。请重新打开管理窗口。") }
            version = image.descriptionForUser
            cancelledDownload = false
            cancelledForSpace = false
            fraction = 0
            let record = try GuestConfiguration.suggested(for: image, network: network)
            installationActivity = ProcessInfo.processInfo.beginActivity(
                options: [.idleSystemSleepDisabled, .userInitiated],
                reason: "MeadowVM 下载和安装 macOS 恢复映像")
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
        message = "正在检查 Apple 恢复映像和本机下载记录…"
        try report("download")
        let transport = AppleTransport(url: url, build: record.build, session: session)
        let epoch = UUID()
        transferEpoch = epoch
        segmented = Task {
            do {
                let result = try await SegmentedDownload.run(transport, store: store, output: output) {
                    [weak self] update in
                    Task { @MainActor in self?.updateTransfer(update, epoch: epoch) }
                }
                segmented = nil
                if cancelledDownload {
                    finishCancellation()
                    return
                }
                if let result {
                    try await validateDownload(result, record)
                } else {
                    startSingleDownload(url, record, output: output)
                }
            } catch {
                segmented = nil
                if cancelledDownload { finishCancellation() } else { fail(error) }
            }
        }
    }

    private func updateTransfer(_ update: TransferUpdate, epoch: UUID) {
        guard epoch == transferEpoch, phase == .download, segmented != nil, !cancelledDownload else {
            return
        }
        message = update.label
        fraction = update.fraction
        if ProcessInfo.processInfo.systemUptime - lastWrite >= 2 { publish("download") }
    }

    private func finishCancellation() {
        release(message: "下载已取消，没有安装或启动 macOS。")
    }

    // Both download modes end here. A completed file is not an installed VM:
    // independently inspect the image's signed build and supported hardware.
    private func validateDownload(_ output: URL, _ record: GuestRecord) async throws {
        ticker?.invalidate()
        fraction = 1
        message = "下载完成，正在检查映像版本与兼容性…"
        try report("download")
        let capture = try RestoreFile(output, managed: true)
        let local = try await VZMacOSRestoreImage.image(from: output)
        try capture.revalidate()
        guard local.isSupported, local.buildVersion == record.build,
            local.mostFeaturefulSupportedConfiguration?.hardwareModel.dataRepresentation == record.hardware
        else { throw GuestError("下载映像与已确认的版本不一致，已停止。") }
        selection = capture
        selected = local
        if cancelledDownload {
            finishCancellation()
            return
        }
        try install(output, record)
    }

    private func startSingleDownload(_ url: URL, _ record: GuestRecord, output: URL) {
        message = "此 Apple 服务器不支持续传，正在重新下载完整映像…"
        let task = session.downloadTask(with: url) { [weak self] temp, response, error in
            do {
                if let error { throw error }
                guard let temp, let http = response as? HTTPURLResponse, http.statusCode == 200,
                    let final = http.url, DownloadGuard.allowed(final)
                else { throw GuestError("Apple 下载未完成。") }
                let transfer = try FileManager.default.attributesOfItem(atPath: temp.path)
                let received = (transfer[.size] as? NSNumber)?.int64Value ?? 0
                guard received > 0, http.expectedContentLength < 0 || received == http.expectedContentLength
                else {
                    throw GuestError("恢复映像下载长度异常，未开始安装。")
                }
                // Move before returning from the download callback. Never replace a user's IPSW.
                try FileManager.default.moveItem(at: temp, to: output)
                Task { @MainActor in
                    guard let self else { return }
                    self.download = nil
                    do { try await self.validateDownload(output, record) } catch {
                        if self.cancelledDownload { self.finishCancellation() } else { self.fail(error) }
                    }
                }
            } catch {
                Task { @MainActor in
                    guard let self else { return }
                    self.download = nil
                    if self.cancelledForSpace {
                        self.fail(GuestError("剩余空间无法容纳下载文件，已停止。请释放空间后重试。"))
                    } else if self.cancelledDownload {
                        self.finishCancellation()
                    } else {
                        self.fail(error)
                    }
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
        segmented?.cancel()
        download?.cancel()
    }
    private func install(_ file: URL, _ record: GuestRecord) throws {
        guard let selection, selection.url.standardizedFileURL == file.standardizedFileURL else {
            throw GuestError("恢复映像路径与所选文件不一致，请重新选择。")
        }
        try selection.revalidate()
        availableSpace = store.freeSpace()
        guard availableSpace > 0 else { throw GuestError(space.advice) }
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
                    self.selection = nil
                    self.license = false
                    self.release(message: "安装完成。请启动虚拟机，在客机中完成设置。")
                } catch { self.fail(error) }
            }
        }
    }

    func start() {
        guard canChange, info.installed, networkConfirmation == nil else { return }
        problem = ""
        do {
            lease = try store.acquire()
            guard let record = try store.record(), record == displayedRecord else {
                throw GuestError("虚拟机配置已更新，请核对网络设置后重新启动。")
            }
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
                let remaining = max(0, task.countOfBytesExpectedToReceive - task.countOfBytesReceived)
                if UInt64(remaining) > store.downloadCapacity() {
                    cancelledForSpace = true
                    cancelDownload()
                    return
                }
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
        if let installationActivity {
            ProcessInfo.processInfo.endActivity(installationActivity)
            self.installationActivity = nil
        }
        if phase == .download {
            selected = nil
            selection = nil
        }
        ticker?.invalidate()
        segmented = nil
        download = nil
        captureKeys = false
        license = false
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
        reload()
        if !failure.isEmpty { problem = failure }
        self.message = message
    }
}
