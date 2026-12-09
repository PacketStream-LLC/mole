import AppKit
import SwiftUI

/// mole's mark, the mole of the icon and of the web's sidebar, as a template image: the menu bar
/// tints it as it does its own symbols.
enum Mark {
    /// Outlined as the web draws it; filled, it says the daemon is serving.
    static func image(filled: Bool, size: CGFloat = 18) -> NSImage {
        let img = NSImage(size: NSSize(width: size, height: size), flipped: true) { _ in
            // The mark's own 24-unit box.
            let t = NSAffineTransform()
            t.scale(by: size / 24)
            t.concat()
            NSColor.black.set()
            func line(_ points: (Double, Double)...) -> NSBezierPath {
                let p = NSBezierPath()
                p.lineWidth = 2
                p.lineCapStyle = .round
                p.lineJoinStyle = .round
                p.move(to: NSPoint(x: points[0].0, y: points[0].1))
                for q in points.dropFirst() { p.line(to: NSPoint(x: q.0, y: q.1)) }
                return p
            }
            // The body coming out of the ground: two quarter turns over the top.
            let body = line((4, 22), (4, 11))
            body.curve(to: NSPoint(x: 12, y: 3), controlPoint1: NSPoint(x: 4, y: 6.58), controlPoint2: NSPoint(x: 7.58, y: 3))
            body.curve(to: NSPoint(x: 20, y: 11), controlPoint1: NSPoint(x: 16.42, y: 3), controlPoint2: NSPoint(x: 20, y: 6.58))
            body.line(to: NSPoint(x: 20, y: 22))
            if filled { body.fill() }
            body.stroke()
            line((2, 22), (22, 22)).stroke()
            // The face is drawn on an outline, and cut out of a filled body.
            if filled { NSGraphicsContext.current?.compositingOperation = .destinationOut }
            line((4.3, 9), (10, 9)).stroke()
            line((14, 9), (19.7, 9)).stroke()
            line((7.5, 12.5), (9.5, 14)).stroke()
            line((16.5, 12.5), (14.5, 14)).stroke()
            let lamp = NSBezierPath(ovalIn: NSRect(x: 10, y: 7, width: 4, height: 4))
            lamp.lineWidth = 2
            lamp.stroke()
            NSBezierPath(roundedRect: NSRect(x: 10, y: 16, width: 4, height: 3.5), xRadius: 1, yRadius: 1).fill()
            return true
        }
        img.isTemplate = true
        return img
    }
}

extension Image {
    static func mole(filled: Bool, size: CGFloat = 18) -> Image {
        Image(nsImage: Mark.image(filled: filled, size: size)).renderingMode(.template)
    }
}
