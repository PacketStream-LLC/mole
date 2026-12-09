import SwiftUI

// The app's own windows draw with macOS's colours, as System Settings does: a card of rows on the
// window's background, a hairline between them.

/// A card of rows, each parted from the next by `PanelDivider`.
struct Panel<Content: View>: View {
    @ViewBuilder let content: Content

    var body: some View {
        VStack(spacing: 0) { content }
            .background(Color(nsColor: .controlBackgroundColor), in: .rect(cornerRadius: 12))
            .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Color(nsColor: .separatorColor).opacity(0.5), lineWidth: 0.5))
    }
}

/// One row of a panel: what it is, a line on it, and its control or state on the right.
struct PanelRow<Trailing: View>: View {
    let symbol: String
    let title: String
    var subtitle: String?
    var tint: Color = .secondary
    @ViewBuilder let trailing: Trailing

    var body: some View {
        HStack(spacing: 14) {
            Image(systemName: symbol)
                .font(.system(size: 15, weight: .medium))
                .foregroundStyle(tint)
                .frame(width: 22)
            VStack(alignment: .leading, spacing: 2) {
                Text(title).font(.body.weight(.medium))
                if let subtitle, !subtitle.isEmpty {
                    Text(subtitle).font(.system(size: 11.5)).foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            Spacer(minLength: 16)
            trailing
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 12)
    }
}

/// The hairline between rows, from under the text, as macOS lists draw it.
struct PanelDivider: View {
    var body: some View {
        Rectangle().fill(Color(nsColor: .separatorColor).opacity(0.45)).frame(height: 0.5).padding(.leading, 52)
    }
}

/// mole's icon, the app's own (Mole.icon).
struct AppMark: View {
    var size: CGFloat = 72

    var body: some View {
        Image(nsImage: NSApp.applicationIconImage).resizable().frame(width: size, height: size).accessibilityLabel("mole")
    }
}

/// A round symbol filled with its colour when on, as Control Center draws its modules.
struct Badge: View {
    let image: Image
    let on: Bool
    var tint: Color = .accentColor
    var size: CGFloat = 30

    var body: some View {
        image
            .font(.system(size: size * 0.45, weight: .semibold))
            .foregroundStyle(on ? .white : .secondary)
            .frame(width: size, height: size)
            .background(on ? AnyShapeStyle(tint.gradient) : AnyShapeStyle(.quaternary), in: .circle)
    }
}

/// Done, or not yet: a row's state on its right.
struct StateLabel: View {
    let on: Bool
    var onText = "Ready"
    var offText = "Skipped"

    var body: some View {
        Label(on ? onText : offText, systemImage: on ? "checkmark.circle.fill" : "minus.circle")
            .font(.callout)
            .foregroundStyle(on ? Color.green : Color.secondary)
            .labelStyle(.titleAndIcon)
    }
}

/// Online or not: a dot and what it says, as a list row's trailing state.
struct StatusDot: View {
    let on: Bool
    let text: String
    var tint: Color?

    var body: some View {
        HStack(spacing: 8) {
            Circle().fill(tint ?? (on ? .green : .gray)).frame(width: 9, height: 9)
            Text(text)
        }
        .accessibilityElement(children: .combine)
    }
}

// Liquid Glass, with a material where the system has no glass yet (before macOS 26).

extension View {
    @ViewBuilder func glass(in shape: some Shape) -> some View {
        if #available(macOS 26.0, *) { glassEffect(.regular, in: shape) } else { background(.regularMaterial, in: shape) }
    }

    @ViewBuilder func prominentGlassButton() -> some View {
        if #available(macOS 26.0, *) { buttonStyle(.glassProminent) } else { buttonStyle(.borderedProminent) }
    }

    @ViewBuilder func glassButton() -> some View {
        if #available(macOS 26.0, *) { buttonStyle(.glass) } else { buttonStyle(.bordered) }
    }
}

/// The menu bar alone once the last of the app's windows closes; one still open keeps it in the Dock.
@MainActor func leaveDock() {
    DispatchQueue.main.async {
        if !NSApp.windows.contains(where: { $0.isVisible && $0.canBecomeMain }) { NSApp.setActivationPolicy(.accessory) }
    }
}
