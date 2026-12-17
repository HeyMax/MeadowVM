import Foundation
import Darwin
import ImageIO

@main
enum Probe {
    static func main() throws {
        let folder = URL(fileURLWithPath:CommandLine.arguments[1])
        let cli = folder.appendingPathComponent("meadowvm")
        let icon = folder.appendingPathComponent("MeadowVM.icns")
        let source = CGImageSourceCreateWithURL(icon as CFURL,nil)!
        precondition(CGImageSourceGetCount(source) == 10)
        let widths = (0..<10).compactMap {CGImageSourceCreateImageAtIndex(source,$0,nil)?.width}
        precondition(widths.sorted() == [16,32,32,64,128,256,256,512,512,1024])
        func core(_ name: String = "", port: String = "17942") -> LaunchCore {
            var env = ProcessInfo.processInfo.environment
            env["MOCK_CASE"] = name
            env["MEADOWVM_PORT"] = port
            env["MEADOWVM_NO_BROWSER"] = "0"
            env["PATH"] = "/invalid"
            return LaunchCore(binary:cli, environment:env)
        }

        for _ in 0..<2 {
            guard case .open(let url) = core().launch(), url.port == 17942 else {fatalError("launch failed")}
        }
        guard case .open(let automatic) = core().launch(automaticPort:true),
              automatic.port == 56789 else {fatalError("automatic port")}
        guard case .invalidResponse = core("unsafe").launch() else {fatalError("URL not rejected")}
        guard case .missingQEMU = core("qemu").launch() else {fatalError("QEMU")}
        guard case .missingSSH = core("ssh").launch() else {fatalError("SSH")}
        let token = String(repeating:"a",count:64)
        for u in ["http://127.0.0.1:0/","http://127.0.0.1:65536/","http://127.0.0.1:1234/extra/",
                  "http://127.0.0.1:1234@localhost/","https://example.invalid:443/"] {
            precondition(LaunchCore.consoleURL(Data((u+"#token="+token).utf8)) == nil)
        }

        // Occupy one ephemeral loopback port for the failure branch. Never touch 17942.
        let fd = socket(AF_INET, SOCK_STREAM, 0)
        precondition(fd >= 0)
        defer {Darwin.close(fd)}
        var addr = sockaddr_in()
        addr.sin_family = sa_family_t(AF_INET)
        addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        addr.sin_addr.s_addr = inet_addr("127.0.0.1")
        var len = socklen_t(addr.sin_len)
        let ok = withUnsafeMutablePointer(to:&addr) {ptr in
            ptr.withMemoryRebound(to:sockaddr.self,capacity:1) { sock in
                Darwin.bind(fd,sock,len) == 0 && getsockname(fd,sock,&len) == 0
            }
        }
        guard ok else {print("Cannot bind loopback for port conflict test");exit(1)}
        let port = UInt16(bigEndian:addr.sin_port)
        guard case .portBusy(let p) = core("fail",port:String(port)).launch(), p == port else {
            fatalError("port conflict")
        }
        print("PASS: icon sizes, repeated up, PATH, dynamic port, busy port, unsafe URL, missing QEMU/SSH")
    }
}
