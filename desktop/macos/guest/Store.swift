import Darwin
import Foundation
import Security
import Virtualization

let GiB: UInt64 = 1024 * 1024 * 1024
let systemDiskBytes = 64 * GiB

struct GuestError: LocalizedError {
    let errorDescription: String?
    init(_ text: String) { errorDescription = text }
}

struct GuestInfo: Codable {
    var phase = "idle"
    var available = false
    var reason = ""
    var installed = false
    var running = false
    var installing = false
    var version = ""
    var progress = 0.0
    var model = ""
    var error = ""
}

struct GuestRecord: Codable, Equatable {
    let folder: String
    let version: String
    let build: String
    let identifier: Data
    let hardware: Data
    let cpu: Int
    let memory: UInt64
    let disk: UInt64
    var mac: String?
    // A disabled adapter must stay offline even with a previous helper that
    // only interprets "mac". Retain its address separately for the next enable.
    var disconnectedMAC: String?
}

struct Activity: Codable {
    var phase: String
    var version: String
    var progress: Double
    var error: String
}

// The same pathname may point to different bytes by the time an installer is
// confirmed. Keep a small local identity snapshot, never a security-scoped URL.
struct RestoreFile: Equatable, Identifiable {
    let url: URL
    let bytes: Int64
    let modifiedSeconds: Int
    let modifiedNanos: Int
    private let changedSeconds: Int
    private let changedNanos: Int
    private let device: dev_t
    private let inode: ino_t
    var id: String { url.lastPathComponent }
    var size: String { ByteCountFormatter.string(fromByteCount: bytes, countStyle: .file) }
    var timestamp: String {
        Date(timeIntervalSince1970: TimeInterval(modifiedSeconds)).formatted(
            date: .abbreviated, time: .shortened)
    }

    init(_ url: URL, managed: Bool = false) throws {
        guard url.isFileURL, url.pathExtension.lowercased() == "ipsw" else {
            throw GuestError("请选择 Mac 上已下载的 IPSW 恢复映像。")
        }
        var entry = stat()
        guard lstat(url.path, &entry) == 0, entry.st_mode & S_IFMT == S_IFREG, entry.st_size > 0,
            access(url.path, R_OK) == 0
        else {
            throw GuestError("恢复映像不可用。请检查文件是否下载完成、可读，且不是符号链接。")
        }
        if managed && (entry.st_uid != geteuid() || entry.st_nlink != 1 || entry.st_mode & 0o022 != 0) {
            throw GuestError("上次下载的恢复映像未通过文件检查。")
        }
        self.url = url
        bytes = entry.st_size
        device = entry.st_dev
        inode = entry.st_ino
        modifiedSeconds = entry.st_mtimespec.tv_sec
        modifiedNanos = entry.st_mtimespec.tv_nsec
        changedSeconds = entry.st_ctimespec.tv_sec
        changedNanos = entry.st_ctimespec.tv_nsec
    }

    func revalidate() throws {
        guard self == (try RestoreFile(url)) else {
            throw GuestError("选定的 IPSW 在检查后发生了变化，请重新选择并核对版本。")
        }
    }
}

struct SpaceCheck {
    let available: UInt64
    let downloads: Bool
    var recommended: UInt64 { systemDiskBytes + (downloads ? 26 * GiB : 0) }
    var low: Bool { available < recommended }
    var advice: String {
        if available == 0 { return "无法确认可用空间，请检查数据目录并刷新。" }
        if low { return "低于建议预留的 \(recommended/GiB) GiB，空间不足可能中断安装。" }
        return downloads ? "建议预留 90 GiB（含下载映像），实际占用取决于版本。" : "建议预留 64 GiB，系统盘按实际写入占用空间。"
    }
}

struct GuestStore {
    let home: URL
    var root: URL { home.appendingPathComponent("macos", isDirectory: true) }
    var lock: URL { root.appendingPathComponent("use.lock") }
    var manifest: URL { root.appendingPathComponent("installed.json") }
    var activity: URL { root.appendingPathComponent("activity.json") }

    enum Hardware { case invalid, unsupported, compatible }
    private let inspect: @Sendable (GuestRecord) -> Hardware

    init(
        home: URL? = nil,
        inspect: @escaping @Sendable (GuestRecord) -> Hardware = { item in
            guard VZMacMachineIdentifier(dataRepresentation: item.identifier) != nil,
                let model = VZMacHardwareModel(dataRepresentation: item.hardware)
            else { return .invalid }
            return model.isSupported ? .compatible : .unsupported
        }
    ) {
        self.inspect = inspect
        let env = ProcessInfo.processInfo.environment["MEADOWVM_HOME"] ?? ""
        self.home =
            home
            ?? (env.isEmpty
                ? FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".meadowvm")
                : URL(fileURLWithPath: env, isDirectory: true).standardizedFileURL)
    }

    static func supported() -> Bool {
        guard geteuid() != 0, VZVirtualMachine.isSupported,
            let task = SecTaskCreateFromSelf(nil),
            SecTaskCopyValueForEntitlement(task, "com.apple.security.virtualization" as CFString, nil)
                as? Bool == true
        else { return false }
        return true
    }

    static func model() -> String {
        var value = [CChar](repeating: 0, count: 128)
        var size = value.count
        guard sysctlbyname("hw.model", &value, &size, nil, 0) == 0 else { return "Apple Silicon" }
        return String(cString: value)
    }

    func freeSpace() -> UInt64 {
        for url in [root, home, home.deletingLastPathComponent()] {
            var s = statfs()
            if statfs(url.path, &s) == 0 {
                return UInt64(s.f_bavail) * UInt64(s.f_bsize)
            }
            if errno != ENOENT { return 0 }
        }
        return 0
    }

    func downloadCapacity() -> UInt64 {
        // During transfer the temporary volume may differ from the private VM volume.
        var s = statfs()
        let destination = freeSpace()
        guard statfs(FileManager.default.temporaryDirectory.path, &s) == 0 else { return destination }
        return min(destination, UInt64(s.f_bavail) * UInt64(s.f_bsize))
    }

    // Show only files written by this helper. Exclude partial files, arbitrary
    // links, foreign files and files outside the private data directory.
    func recoveryImages() throws -> [RestoreFile] {
        guard try directory(home, create: false), try directory(root, create: false) else { return [] }
        return try FileManager.default.contentsOfDirectory(atPath: root.path).compactMap { name in
            guard name.hasPrefix("Restore-"), name.hasSuffix(".ipsw"),
                let id = UUID(uuidString: String(name.dropFirst(8).dropLast(5))),
                "Restore-" + id.uuidString + ".ipsw" == name
            else { return nil }
            return try? RestoreFile(root.appendingPathComponent(name), managed: true)
        }.sorted {
            $0.modifiedSeconds == $1.modifiedSeconds
                ? $0.id < $1.id : $0.modifiedSeconds > $1.modifiedSeconds
        }
    }

    // Just an informational hint. Resume only trusts ranges checked against the
    // fresh Apple validator and re-hashed from a private, open file descriptor.
    func hasPartialDownload() -> Bool {
        guard (try? directory(home, create: false)) == true, (try? directory(root, create: false)) == true,
            let entries = try? FileManager.default.contentsOfDirectory(atPath: root.path)
        else { return false }
        return entries.contains { name in
            guard name.hasPrefix(".restore-"), name.hasSuffix(".partial") else { return false }
            let key = name.dropFirst(9).dropLast(8)
            guard key.utf8.count == 64, key.allSatisfy({ "0123456789abcdef".contains($0) }) else {
                return false
            }
            var info = stat()
            return lstat(root.appendingPathComponent(name).path, &info) == 0 && regular(info)
                && info.st_size > 0 && info.st_mode & 0o077 == 0
        }
    }

    private func directory(_ url: URL, create: Bool) throws -> Bool {
        var s = stat()
        if lstat(url.path, &s) != 0 {
            guard errno == ENOENT else { throw GuestError("无法访问实验环境目录。") }
            guard create else { return false }
            guard mkdir(url.path, 0o700) == 0 || errno == EEXIST, lstat(url.path, &s) == 0 else {
                throw GuestError("无法创建私有目录。请检查路径、权限和磁盘空间。")
            }
        }
        guard s.st_mode & S_IFMT == S_IFDIR, s.st_uid == geteuid(), s.st_mode & 0o077 == 0 else {
            throw GuestError("数据目录必须由当前用户独占，权限为 700，且不能是符号链接。")
        }
        return true
    }

    private func regular(_ s: stat) -> Bool {
        s.st_mode & S_IFMT == S_IFREG && s.st_nlink == 1 && s.st_uid == geteuid() && s.st_mode & 0o022 == 0
    }

    private func bytes(_ url: URL) throws -> Data? {
        let fd = open(url.path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC | O_NONBLOCK)
        if fd < 0 {
            if errno == ENOENT { return nil }
            throw GuestError("无法安全读取实验环境配置。原有文件已保留。")
        }
        let handle = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        defer { try? handle.close() }
        var info = stat()
        guard fstat(fd, &info) == 0, regular(info), (1...131072).contains(info.st_size),
            let data = try handle.read(upToCount: 131072), data.count == info.st_size
        else { throw GuestError("实验环境配置不完整或不安全。原有文件已保留。") }
        return data
    }

    private func read<T: Decodable>(_ url: URL, _ kind: T.Type) throws -> T? {
        guard let data = try bytes(url) else { return nil }
        guard let value = try? JSONDecoder().decode(kind, from: data)
        else { throw GuestError("实验环境配置不完整或不安全。原有文件已保留。") }
        return value
    }

    func record() throws -> GuestRecord? {
        guard try directory(home, create: false), try directory(root, create: false) else { return nil }
        guard let item = try read(manifest, GuestRecord.self) else { return nil }
        guard let uuid = UUID(uuidString: item.folder), uuid.uuidString == item.folder,
            item.disk == systemDiskBytes, (1...256).contains(item.cpu),
            item.memory >= GiB, item.memory <= 1024 * GiB,
            inspect(item) != .invalid
        else { throw GuestError("硬件标识或磁盘记录无效，拒绝覆盖。") }
        let folder = root.appendingPathComponent(item.folder, isDirectory: true)
        guard try directory(folder, create: false) else { throw GuestError("找不到实验虚拟机目录。") }
        for file in ["Disk.raw", "AuxiliaryStorage"] {
            var s = stat()
            guard lstat(folder.appendingPathComponent(file).path, &s) == 0, regular(s),
                file == "Disk.raw" ? s.st_size == Int64(item.disk) : s.st_size > 0
            else { throw GuestError("虚拟磁盘或辅助存储缺失或未通过安全检查。原文件不会被替换。") }
        }
        return item
    }

    // Readers never create a path. A held exclusive lock indicates a live owner,
    // so a stale status file left after a crash cannot report a running guest.
    func busy() throws -> Bool {
        guard try directory(home, create: false), try directory(root, create: false) else { return false }
        let fd = open(lock.path, O_RDONLY | O_SHLOCK | O_NONBLOCK | O_NOFOLLOW | O_CLOEXEC)
        if fd >= 0 {
            close(fd)
            return false
        }
        if errno == ENOENT { return false }
        if errno == EWOULDBLOCK { return true }
        throw GuestError("无法安全读取实验环境使用状态。")
    }

    func status() -> GuestInfo {
        var info = GuestInfo()
        info.model = Self.model()
        guard Self.supported() else {
            info.reason = "需要支持硬件虚拟化的 Apple 芯片 Mac、普通账户和正确签名的原生组件。"
            return info
        }
        do {
            let record = try record()
            let active = try busy()
            info.installed = record != nil
            info.version = record?.version ?? ""
            if let record, inspect(record) != .compatible {
                info.reason = "这台 Mac 不兼容已安装的虚拟硬件。不会改写原配置。"
                return info
            }
            if try directory(home, create: false), try directory(root, create: false),
                let a = try read(activity, Activity.self)
            {
                info.error = a.error
                if active {
                    if ["download", "install", "starting", "running", "stopping"].contains(a.phase) {
                        info.phase = a.phase
                    }
                    info.running = ["running", "stopping"].contains(a.phase)
                    info.installing = ["download", "install"].contains(a.phase)
                    if info.installing { info.version = a.version }
                    info.progress = min(1, max(0, a.progress))
                } else if ["download", "install"].contains(a.phase) && record == nil {
                    info.error = "上次安装中断，已保留未完成的文件。"
                }
            }
            info.available = true
        } catch {
            info.reason = error.localizedDescription
            info.error = info.reason
        }
        return info
    }

    /// Called only after an explicit user action. Keep the returned handle alive
    /// for the entire download, installer or running VM lifecycle.
    func acquire() throws -> FileHandle {
        _ = try directory(home, create: true)
        _ = try directory(root, create: true)
        let fd = open(lock.path, O_RDWR | O_CREAT | O_EXLOCK | O_NONBLOCK | O_NOFOLLOW | O_CLOEXEC, 0o600)
        guard fd >= 0 else { throw GuestError("另一个原生窗口正在使用此环境，或目录不可写。") }
        var s = stat()
        guard fstat(fd, &s) == 0, regular(s) else {
            close(fd)
            throw GuestError("锁文件不安全。")
        }
        return FileHandle(fileDescriptor: fd, closeOnDealloc: true)
    }

    // Confirmation is tied to the complete record the user saw. Re-read under
    // the same exclusive lease as install/start to reject stale or concurrent edits.
    func setNetwork(_ enabled: Bool, expected: GuestRecord) throws {
        let owner = try acquire()
        defer { try? owner.close() }
        guard let current = try record(), current == expected, inspect(current) == .compatible,
            let original = try bytes(manifest),
            try JSONDecoder().decode(GuestRecord.self, from: original) == current,
            var raw = try JSONSerialization.jsonObject(with: original) as? [String: Any]
        else { throw GuestError("虚拟机配置已变化。请刷新并重新确认网络。") }
        if (current.mac != nil) == enabled { return }
        let address =
            current.mac ?? current.disconnectedMAC ?? VZMACAddress.randomLocallyAdministered().string
        guard VZMACAddress(string: address) != nil else { throw GuestError("已保存的网卡地址无效，原配置已保留。") }
        var next = current
        next.mac = enabled ? address : nil
        next.disconnectedMAC = enabled ? nil : address
        raw["mac"] = next.mac
        raw["disconnectedMAC"] = next.disconnectedMAC
        // Preserve fields from newer versions. Only installed.json is the live
        // configuration. The original creation record, disk and firmware stay intact.
        let data = try JSONSerialization.data(withJSONObject: raw, options: [.sortedKeys])
        guard data.count <= 131072, try JSONDecoder().decode(GuestRecord.self, from: data) == next,
            try bytes(manifest) == original
        else { throw GuestError("无法安全更新网络，原配置已保留。") }
        try data.write(to: manifest, options: .atomic)
    }

    func publish(_ a: Activity) throws {
        try JSONEncoder().encode(a).write(to: activity, options: .atomic)
    }

    func allocate(_ item: GuestRecord) throws {
        let folder = root.appendingPathComponent(item.folder)
        guard UUID(uuidString: item.folder)?.uuidString == item.folder,
            mkdir(folder.path, 0o700) == 0
        else { throw GuestError("无法创建全新的实验环境目录。") }
        let disk = folder.appendingPathComponent("Disk.raw")
        let fd = open(disk.path, O_RDWR | O_EXCL | O_CREAT | O_NOFOLLOW | O_CLOEXEC, 0o600)
        guard fd >= 0 else { throw GuestError("创建虚拟磁盘失败。") }
        defer { close(fd) }
        guard ftruncate(fd, off_t(item.disk)) == 0 else { throw GuestError("无法分配虚拟磁盘。") }
        try JSONEncoder().encode(item).write(
            to: folder.appendingPathComponent("record.json"), options: .withoutOverwriting)
    }

    func commit(_ item: GuestRecord) throws {
        let pending = root.appendingPathComponent(UUID().uuidString + ".pending")
        try JSONEncoder().encode(item).write(to: pending, options: .withoutOverwriting)
        guard renamex_np(pending.path, manifest.path, UInt32(RENAME_EXCL)) == 0 else {
            throw GuestError("无法发布安装记录，虚拟磁盘和原有配置均已保留。")
        }
    }
}
