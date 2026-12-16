import SwiftUI

/// What the menu bar item opens: how the daemon is doing, and the ways into the app's windows.
/// Signing in and settings happen in those windows, not here.
struct MenuPanel: View {
    @Environment(Mole.self) private var mole
    @Environment(\.openWindow) private var openWindow
    @Environment(\.openSettings) private var openSettings

    var body: some View {
        @Bindable var mole = mole
        VStack(spacing: 10) {
            HStack(spacing: 10) {
                Badge(mole: mole, size: 34)
                VStack(alignment: .leading, spacing: 1) {
                    Text(mole.title).font(.headline)
                    Text(mole.detail).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                }
                Spacer(minLength: 4)
                Toggle("Serve this Mac's tunnels", isOn: $mole.serving)
                    .toggleStyle(.switch).labelsHidden()
                    .disabled(mole.signedOut)
            }
            .padding(10)
            .glass(in: .rect(cornerRadius: 16))

            if !mole.problem.isEmpty {
                Label(mole.problem, systemImage: "exclamationmark.triangle.fill")
                    .font(.caption).foregroundStyle(.red).textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }

            if let newer = mole.newerRelease {
                Button { NSWorkspace.shared.open(newer.url) } label: {
                    Label("mole \(newer.latest) is available", systemImage: "arrow.down.circle").frame(maxWidth: .infinity, alignment: .leading)
                }
                .buttonStyle(.borderless).font(.callout)
            }

            if mole.signedOut {
                Button { show(Setup.windowID) } label: {
                    Label("Sign In…", systemImage: "person.crop.circle.badge.plus").frame(maxWidth: .infinity)
                }
                .prominentGlassButton().controlSize(.large)
            } else {
                Button { show(DashboardView.windowID) } label: {
                    Label("Dashboard", systemImage: "rectangle.split.2x1").frame(maxWidth: .infinity)
                }
                .prominentGlassButton().controlSize(.large)
            }

            HStack {
                Button("Settings…") {
                    openSettings()
                    NSApp.activate()
                }
                Spacer()
                Button("About mole") {
                    NSApp.orderFrontStandardAboutPanel()
                    NSApp.activate()
                }
                Spacer()
                Button("Quit") { NSApp.terminate(nil) }.keyboardShortcut("q")
            }
            .buttonStyle(.borderless).font(.callout)
        }
        .padding(12)
        .frame(width: 300)
        // Tunnels added in the console, or a sign-in made with the CLI, show the next time it opens.
        .task { await mole.refresh() }
    }

    private func show(_ id: String) {
        if id == Setup.windowID { Setup.done = false }
        openWindow(id: id)
        NSApp.activate()
    }
}
