import SwiftUI

@main
struct MoleApp: App {
    @NSApplicationDelegateAdaptor private var delegate: AppDelegate
    @State private var mole = Mole.shared

    init() {
        Task { @MainActor in await Mole.shared.refresh() }
    }

    var body: some Scene {
        MenuBarExtra {
            Panel().environment(mole)
        } label: {
            Image(systemName: mole.daemon == .running ? "point.3.filled.connected.trianglepath.dotted" : "point.3.connected.trianglepath.dotted")
                .accessibilityLabel("mole")
        }
        .menuBarExtraStyle(.window)
    }
}

final class AppDelegate: NSObject, NSApplicationDelegate {
    func applicationWillTerminate(_ notification: Notification) {
        MainActor.assumeIsolated { Mole.shared.stopAndWait() }
    }
}
