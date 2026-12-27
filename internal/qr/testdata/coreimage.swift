// The symbols in coreimage.txt, drawn by another encoder: macOS's own, Core
// Image's CIQRCodeGenerator at level M. It reads texts from standard input, a
// line each, and prints "# " and the text, then the symbol without its light
// border, a row a line, "#" for dark and "." for light:
//
//	sed -n 's/^# //p' coreimage.txt | swift coreimage.swift
import CoreImage
import Foundation

let context = CIContext(options: [.useSoftwareRenderer: true])
while let text = readLine() {
    let filter = CIFilter(name: "CIQRCodeGenerator")!
    filter.setValue(Data(text.utf8), forKey: "inputMessage")
    filter.setValue("M", forKey: "inputCorrectionLevel")
    let image = filter.outputImage!
    let w = Int(image.extent.width), h = Int(image.extent.height)
    var px = [UInt8](repeating: 0, count: w * h * 4)
    context.render(image, toBitmap: &px, rowBytes: w * 4, bounds: image.extent, format: .RGBA8, colorSpace: nil)
    let dark = (0..<h).map { y in (0..<w).map { x in px[(y * w + x) * 4] < 128 } }
    let rows = dark.indices.filter { dark[$0].contains(true) }
    let columns = (0..<w).filter { x in dark.contains { $0[x] } }
    print("# " + text)
    for y in rows.first!...rows.last! {
        print(String(dark[y][columns.first!...columns.last!].map { $0 ? "#" : "." }))
    }
}
