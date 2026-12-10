import Charts
import SwiftUI

/// The app's own window: how the daemon is doing and what its tunnels carried on the left, what the daemon says on
/// the right, and its controls in the toolbar. Settings stay under ⌘,.
struct DashboardView: View {
    static let windowID = "dashboard"

    @Environment(Mole.self) private var mole
    @Environment(\.openWindow) private var openWindow
    @Environment(\.openSettings) private var openSettings
    @AppStorage(SettingsTab.key) private var settingsTab = SettingsTab.account

    var body: some View {
        HSplitView {
            overview.frame(minWidth: 320, idealWidth: 360, maxWidth: 440)
            LogView().frame(minWidth: 360, maxWidth: .infinity, maxHeight: .infinity)
        }
        .frame(minWidth: 760, minHeight: 460)
        .navigationTitle("mole")
        .toolbar { controls }
        // A window to switch to: in the Dock and ⌘-Tab while it is open, the menu bar alone once it closes.
        .onAppear {
            NSApp.setActivationPolicy(.regular)
            NSApp.activate()
        }
        .onDisappear { leaveDock() }
        // The numbers move while it is open.
        .task {
            while !Task.isCancelled {
                await mole.refresh()
                try? await Task.sleep(for: .seconds(5))
            }
        }
    }

    private var overview: some View {
        ScrollView {
            VStack(spacing: 18) {
                VStack(spacing: 12) {
                    Badge(mole: mole, size: 64)
                    VStack(spacing: 3) {
                        Text(mole.title).font(.system(size: 22, weight: .semibold))
                        Text(mole.detail).font(.callout).foregroundStyle(.secondary).multilineTextAlignment(.center)
                    }
                    if !mole.problem.isEmpty {
                        Label(mole.problem, systemImage: "exclamationmark.triangle.fill")
                            .font(.caption).foregroundStyle(.red).textSelection(.enabled)
                            .multilineTextAlignment(.center).fixedSize(horizontal: false, vertical: true)
                    }
                    if mole.signedOut {
                        Button {
                            Setup.done = false
                            openWindow(id: Setup.windowID)
                        } label: { Text("Sign In…").frame(minWidth: 120) }
                            .buttonStyle(.borderedProminent).controlSize(.large)
                    }
                }
                .frame(maxWidth: .infinity)
                .padding(.top, 12)

                if !mole.signedOut { metrics }
            }
            .padding(20)
        }
        .background(Color(nsColor: .windowBackgroundColor))
    }

    /// What flows through this Mac's tunnels, drawn: now from the daemon's own count, the day from the tower's.
    private var metrics: some View {
        VStack(alignment: .leading, spacing: 14) {
            graph("Throughput", note: "Peer-to-peer and relayed, last 5 minutes") {
                Chart(mole.samples) { s in
                    LineMark(x: .value("Time", s.at), y: .value("Rate", s.down), series: .value("Direction", "Down"))
                        .foregroundStyle(by: .value("Direction", "Down"))
                    LineMark(x: .value("Time", s.at), y: .value("Rate", s.up), series: .value("Direction", "Up"))
                        .foregroundStyle(by: .value("Direction", "Up"))
                }
                .chartXScale(domain: Date.now.addingTimeInterval(-300)...Date.now)
                .chartYAxis { bytes(suffix: "/s") }
            }
            graph("Connections", note: "Open right now, by the path they took") {
                Chart(mole.samples) { s in
                    AreaMark(x: .value("Time", s.at), y: .value("Open", s.direct)).foregroundStyle(by: .value("Path", "Peer-to-peer"))
                    AreaMark(x: .value("Time", s.at), y: .value("Open", s.relayed)).foregroundStyle(by: .value("Path", "Relayed"))
                }
                .chartXScale(domain: Date.now.addingTimeInterval(-300)...Date.now)
            }
            graph("Last 24 Hours", note: mole.trafficError.isEmpty ? "As the tower has it: relayed counted by its servers, peer-to-peer as reported by the clients serving it" : "The tower did not give its numbers: \(mole.trafficError)") {
                Chart(Array((mole.traffic?.rows.filter { $0.at != nil } ?? []).enumerated()), id: \.offset) { _, row in
                    BarMark(x: .value("Hour", row.at ?? .now, unit: .hour), y: .value("Bytes", Double(row.bytes_up + row.bytes_down)))
                        .foregroundStyle(by: .value("Path", row.path))
                }
                // The same colours as the connections above, whichever path the tower lists first.
                .chartForegroundStyleScale(domain: ["Peer-to-peer", "Relayed"])
                .chartXScale(domain: Date.now.addingTimeInterval(-86400)...Date.now)
                .chartYAxis { bytes(suffix: "") }
            }
            Panel {
                PanelRow(symbol: "arrow.left.arrow.right", title: "Tunnels on this Mac", subtitle: mole.mine.map { "\($0.client_id.isEmpty ? 0 : $0.tunnels.count)" }) {
                    Button("Manage…") {
                        settingsTab = .tunnels
                        openSettings()
                    }
                }
            }
        }
    }

    private func graph(_ title: String, note: String, @ViewBuilder chart: () -> some View) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(title).font(.headline)
            Text(note).font(.caption).foregroundStyle(.secondary).textSelection(.enabled).fixedSize(horizontal: false, vertical: true)
            Panel { chart().frame(height: 110).padding(12) }
        }
    }

    private func bytes(suffix: String) -> some AxisContent {
        AxisMarks { value in
            AxisGridLine()
            AxisValueLabel {
                if let n = value.as(Double.self) { Text(Int64(n).formatted(.byteCount(style: .binary)) + suffix) }
            }
        }
    }

    @ToolbarContentBuilder private var controls: some ToolbarContent {
        ToolbarItemGroup {
            Button(mole.serving ? "Stop" : "Start", systemImage: mole.serving ? "stop.fill" : "play.fill") {
                mole.serving.toggle()
            }
            .disabled(mole.signedOut)
            .help(mole.serving ? "Stop serving this Mac's tunnels" : "Serve this Mac's tunnels")
        }
        ToolbarItemGroup {
            if mole.console != nil {
                Button("Open Console", systemImage: "safari") { mole.openConsole() }
                    .help("Manage tunnels in the browser")
            }
            SettingsLink { Label("Settings", systemImage: "gearshape") }
                .help("Settings (⌘,)")
        }
    }
}

/// The daemon's output, newest at the bottom.
struct LogView: View {
    @Environment(Mole.self) private var mole

    var body: some View {
        if mole.logs.isEmpty {
            ContentUnavailableView("No log yet", systemImage: "text.alignleft", description: Text("What mole reports shows here once it starts."))
        } else {
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 4) {
                    ForEach(mole.logs) { line in
                        Text(line.text).font(.caption.monospaced()).textSelection(.enabled)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(12)
            }
            // The system's own following: at the bottom it stays there, scrolled up it is left alone.
            .defaultScrollAnchor(.bottom)
        }
    }
}
