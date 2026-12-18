import Foundation
import Virtualization

extension VZMacOSRestoreImage {
    var descriptionForUser: String {
        let v = operatingSystemVersion
        return "macOS \(v.majorVersion).\(v.minorVersion).\(v.patchVersion) (\(buildVersion))"
    }
}

struct InstallationOptions {
    enum Network: String { case nat, isolated }
    let file: URL?
    let network: Network

    init?(_ arguments: [String]) {
        var args = arguments[...]
        switch args.popFirst() {
        case "--install-latest": file = nil
        case "--install-file":
            guard let path = args.popFirst(), !path.isEmpty, !path.hasPrefix("--") else { return nil }
            file = URL(fileURLWithPath: path)
        default: return nil
        }
        var accepted = false
        var choice: Network?
        while let option = args.popFirst() {
            switch option {
            case "--accept-apple-license" where !accepted: accepted = true
            case "--network" where choice == nil:
                guard let value = args.popFirst(), let mode = Network(rawValue: value) else { return nil }
                choice = mode
            default: return nil
            }
        }
        guard accepted else { return nil }
        network = choice ?? .nat
    }
}

struct GuestConfiguration {
    static func suggested(for image: VZMacOSRestoreImage, network: Bool) throws -> GuestRecord {
        guard image.isSupported, let req = image.mostFeaturefulSupportedConfiguration,
            req.hardwareModel.isSupported
        else {
            throw GuestError("当前 Mac 不支持这个恢复映像，请选择兼容的 IPSW。")
        }
        let host = ProcessInfo.processInfo
        let cpus = max(req.minimumSupportedCPUCount, min(4, max(2, host.activeProcessorCount / 2)))
        let ram = max(req.minimumSupportedMemorySize, min(8, max(4, host.physicalMemory / GiB / 3)) * GiB)
        guard cpus <= VZVirtualMachineConfiguration.maximumAllowedCPUCount,
            ram <= VZVirtualMachineConfiguration.maximumAllowedMemorySize, ram <= host.physicalMemory * 3 / 4
        else {
            throw GuestError("恢复映像所需的 CPU 或内存超出当前主机可用范围。")
        }
        return GuestRecord(
            folder: UUID().uuidString, version: image.descriptionForUser, build: image.buildVersion,
            identifier: VZMacMachineIdentifier().dataRepresentation,
            hardware: req.hardwareModel.dataRepresentation, cpu: cpus, memory: ram, disk: systemDiskBytes,
            mac: network ? VZMACAddress.randomLocallyAdministered().string : nil)
    }

    static func machine(_ item: GuestRecord, store: GuestStore, installing: Bool) throws -> VZVirtualMachine
    {
        let config = try configuration(item, store: store, installing: installing)
        return VZVirtualMachine(configuration: config, queue: .main)
    }

    static func configuration(_ item: GuestRecord, store: GuestStore, installing: Bool) throws
        -> VZVirtualMachineConfiguration
    {
        guard let identifier = VZMacMachineIdentifier(dataRepresentation: item.identifier),
            let model = VZMacHardwareModel(dataRepresentation: item.hardware), model.isSupported
        else {
            throw GuestError("虚拟硬件标识无效，或不兼容当前主机。")
        }
        let folder = store.root.appendingPathComponent(item.folder)
        let auxURL = folder.appendingPathComponent("AuxiliaryStorage")
        let platform = VZMacPlatformConfiguration()
        platform.machineIdentifier = identifier
        platform.hardwareModel = model
        if installing {
            // No .allowOverwrite. A reinstall cannot replace existing firmware.
            platform.auxiliaryStorage = try VZMacAuxiliaryStorage(
                creatingStorageAt: auxURL, hardwareModel: model, options: [])
        } else {
            platform.auxiliaryStorage = VZMacAuxiliaryStorage(url: auxURL)
        }
        let config = VZVirtualMachineConfiguration()
        config.platform = platform
        config.bootLoader = VZMacOSBootLoader()
        config.cpuCount = item.cpu
        config.memorySize = item.memory
        let disk = try VZDiskImageStorageDeviceAttachment(
            url: folder.appendingPathComponent("Disk.raw"), readOnly: false)
        config.storageDevices = [VZVirtioBlockDeviceConfiguration(attachment: disk)]
        let gpu = VZMacGraphicsDeviceConfiguration()
        gpu.displays = [
            VZMacGraphicsDisplayConfiguration(
                widthInPixels: 1920, heightInPixels: 1200, pixelsPerInch: 144)
        ]
        config.graphicsDevices = [gpu]
        config.keyboards = [VZUSBKeyboardConfiguration()]
        config.pointingDevices = [VZUSBScreenCoordinatePointingDeviceConfiguration()]
        config.entropyDevices = [VZVirtioEntropyDeviceConfiguration()]
        if let raw = item.mac {
            guard let mac = VZMACAddress(string: raw) else { throw GuestError("虚拟网卡地址无效。") }
            let adapter = VZVirtioNetworkDeviceConfiguration()
            adapter.macAddress = mac
            adapter.attachment = VZNATNetworkDeviceAttachment()
            config.networkDevices = [adapter]
        }
        try config.validate()
        return config
    }
}

final class DownloadGuard: NSObject, URLSessionTaskDelegate {
    static func allowed(_ url: URL) -> Bool {
        guard url.scheme == "https", let host = url.host?.lowercased(),
            url.user == nil, url.password == nil, url.port == nil || url.port == 443
        else { return false }
        return host.hasSuffix(".apple.com") || host.hasSuffix(".cdn-apple.com") || host == "apple.com"
    }

    func urlSession(
        _ session: URLSession, task: URLSessionTask,
        willPerformHTTPRedirection response: HTTPURLResponse, newRequest request: URLRequest,
        completionHandler: @escaping (URLRequest?) -> Void
    ) {
        completionHandler(request.url.map(Self.allowed) == true ? request : nil)
    }
}
