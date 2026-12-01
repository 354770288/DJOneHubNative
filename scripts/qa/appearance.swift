import AppKit
import CoreGraphics

let args = CommandLine.arguments
func save(_ image: NSImage, to path: String) throws {
    let size = NSSize(width: 128, height: 128)
    let canvas = NSImage(size: size)
    canvas.lockFocus()
    image.draw(in: NSRect(origin: .zero, size: size))
    canvas.unlockFocus()
    guard let data = canvas.tiffRepresentation, let rep = NSBitmapImageRep(data: data),
          let png = rep.representation(using: .png, properties: [:]) else { exit(1) }
    try png.write(to: URL(fileURLWithPath: path))
}
switch args[1] {
case "icon":
    try save(NSWorkspace.shared.icon(forFile: args[2]), to: args[3])
case "running":
    guard let app = NSRunningApplication.runningApplications(withBundleIdentifier: "com.djonehub.native").first,
          let icon = app.icon else { exit(1) }
    print("path=\(app.bundleURL?.path ?? "?") pid=\(app.processIdentifier) accessory=\(app.activationPolicy == .accessory)")
    guard app.bundleURL?.path == "/Applications/DJOneHub.app" else { exit(1) }
    try save(icon, to: args[2])
case "window":
    let windows = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] ?? []
    for w in windows where w[kCGWindowOwnerName as String] as? String == args[2] && w[kCGWindowLayer as String] as? Int == 0 {
        guard let b = w[kCGWindowBounds as String] as? [String: Any], let width = b["Width"] as? NSNumber,
              width.doubleValue > 350, let id = w[kCGWindowNumber as String] as? NSNumber else { continue }
        if args.count > 3 && !(w[kCGWindowName as String] as? String ?? "").contains(args[3]) { continue }
        print(id); exit(0)
    }
    exit(1)
case "quit":
    for app in NSRunningApplication.runningApplications(withBundleIdentifier: "com.djonehub.native") { _ = app.terminate() }
default: exit(2)
}
