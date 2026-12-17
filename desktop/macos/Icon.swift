import AppKit
import Foundation
import ImageIO
import UniformTypeIdentifiers

// Render the same SVG as the console without a graphics toolchain or network.
let source = URL(fileURLWithPath: CommandLine.arguments[1])
let output = URL(fileURLWithPath: CommandLine.arguments[2])
guard let destination = CGImageDestinationCreateWithURL(
    output as CFURL, UTType.icns.identifier as CFString, 10, nil
) else {throw CocoaError(.fileWriteUnknown)}
let svg = try String(contentsOf: source, encoding: .utf8)
    .replacingOccurrences(of: "<svg ", with: "<svg width=\"1024\" height=\"1024\" ")
guard let mark = NSImage(data: Data(svg.utf8)) else {throw CocoaError(.fileReadCorruptFile)}
for points in [16,32,128,256,512] {
    for scale in [1,2] {
        let pixels = points * scale
        let bitmap = NSBitmapImageRep(bitmapDataPlanes:nil, pixelsWide:pixels, pixelsHigh:pixels,
            bitsPerSample:8, samplesPerPixel:4, hasAlpha:true, isPlanar:false,
            colorSpaceName:.deviceRGB, bytesPerRow:0, bitsPerPixel:0)!
        NSGraphicsContext.saveGraphicsState()
        let graphics = NSGraphicsContext(bitmapImageRep:bitmap)!
        graphics.imageInterpolation = .high
        NSGraphicsContext.current = graphics
        let side = CGFloat(pixels)
        let rect = CGRect(x:0, y:0, width:side, height:side).insetBy(dx:side*0.065, dy:side*0.065)
        mark.draw(in:rect, from:.zero, operation:.sourceOver, fraction:1)
        NSGraphicsContext.restoreGraphicsState()
        guard let center = bitmap.colorAt(x:pixels/2,y:pixels/2), center.alphaComponent>0.95,
              let image = bitmap.cgImage else {throw CocoaError(.fileWriteUnknown)}
        let dpi = scale*72
        CGImageDestinationAddImage(destination,image,[
            kCGImagePropertyDPIWidth:dpi,
            kCGImagePropertyDPIHeight:dpi,
        ] as CFDictionary)
    }
}
guard CGImageDestinationFinalize(destination),
      let source = CGImageSourceCreateWithURL(output as CFURL,nil),
      CGImageSourceGetCount(source) == 10 else {throw CocoaError(.fileWriteUnknown)}
